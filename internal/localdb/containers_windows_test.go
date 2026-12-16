//go:build windows

package localdb

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// An engine on a named pipe is read through the same code as a socket.
func TestNamedPipe(t *testing.T) {
	kernel32 := windows.NewLazySystemDLL("kernel32.dll")
	name := fmt.Sprintf(`\\.\pipe\dgopher-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	name16, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	const pipeAccessDuplex, pipeTypeByte = 3, 0
	h, _, callErr := kernel32.NewProc("CreateNamedPipeW").Call(
		uintptr(unsafe.Pointer(name16)), pipeAccessDuplex, pipeTypeByte, 1, 4096, 4096, 0, 0)
	if syscall.Handle(h) == syscall.InvalidHandle {
		t.Fatal("CreateNamedPipeW:", callErr)
	}
	served := make(chan error, 1)
	go func() {
		server := os.NewFile(h, name)
		defer server.Close()
		const errorPipeConnected = syscall.Errno(535)
		if ok, _, err := kernel32.NewProc("ConnectNamedPipe").Call(h, 0); ok == 0 && !errors.Is(err, errorPipeConnected) {
			served <- err
			return
		}
		req, err := http.ReadRequest(bufio.NewReader(server))
		if err != nil {
			served <- err
			return
		}
		if req.Method != http.MethodGet || req.URL.Path != "/containers/json" || req.Host != "docker" {
			served <- fmt.Errorf("request %s %s host %s", req.Method, req.URL.Path, req.Host)
			return
		}
		body := `[{"Id":"5e7a","Names":["/web"],"Image":"nginx:1.29"}]`
		_, err = fmt.Fprintf(server, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
		_, _, _ = kernel32.NewProc("FlushFileBuffers").Call(h)
		served <- err
	}()

	ctx, cancel := context.WithTimeout(context.Background(), searchTimeout)
	defer cancel()
	var list []struct{ Names []string }
	if err := get(ctx, Endpoint{"npipe", name}, "/containers/json", &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || len(list[0].Names) != 1 || list[0].Names[0] != "/web" {
		t.Errorf("list = %+v", list)
	}
	if err := <-served; err != nil {
		t.Error("server:", err)
	}
}
