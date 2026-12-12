package audit

import (
	"bufio"
	"io"
	"os"
)

// VerifyFile checks a log exported to a file, using the same chain and
// pruned-origin rules as Verify.
func VerifyFile(path string) (Verification, error) {
	f, err := os.Open(path)
	if err != nil {
		return Verification{}, err
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64*1024)
	var seg segCheck
	for {
		line, rerr := br.ReadBytes('\n')
		if rerr != nil && rerr != io.EOF {
			return Verification{}, rerr
		}
		if rerr == io.EOF && len(line) == 0 {
			break
		}
		if !seg.next(trimLineEnd(line)) {
			return stitchSegments([]segCheck{seg}, 0), nil
		}
		if rerr == io.EOF {
			break
		}
	}
	return stitchSegments([]segCheck{seg}, 0), nil
}
