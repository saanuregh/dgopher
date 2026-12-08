package app_test

import (
	"os"
	"strconv"
	"testing"
	"time"

	"dgopher/internal/testutil"
)

func TestMain(m *testing.M) {
	if os.Getenv("DGOPHER_APP_HELPER") == "1" {
		if i := indexOf(os.Args, "helper"); i >= 0 {
			os.Exit(helper(os.Args[i+1:]))
		}
	}
	os.Exit(testutil.Main(m))
}

// helper is the test binary run as a connection's command, which the
// app's tests name as "<binary> helper <what> …": touch a file, then
// end with a status or keep running, for a while or for good.
func helper(args []string) int {
	switch args[0] {
	case "touch": // touch FILE STATUS
		os.WriteFile(args[1], nil, 0o644)
		n, _ := strconv.Atoi(args[2])
		return n
	case "fail": // fail MESSAGE STATUS: print MESSAGE to stderr, end with STATUS
		os.Stderr.WriteString(args[1] + "\n")
		n, _ := strconv.Atoi(args[2])
		return n
	case "keep": // keep FILE SECONDS STATUS: touch, run SECONDS (0 for good), end with STATUS
		os.WriteFile(args[1], nil, 0o644)
		secs, _ := strconv.Atoi(args[2])
		if secs == 0 {
			select {}
		}
		time.Sleep(time.Duration(secs) * time.Second)
		n, _ := strconv.Atoi(args[3])
		os.Stderr.WriteString("lost connection to pod\n")
		return n
	}
	return 2
}

func indexOf(args []string, s string) int {
	for i, a := range args {
		if a == s {
			return i
		}
	}
	return -1
}
