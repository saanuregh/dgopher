package audit

import (
	"bufio"
	"os"
)

// VerifyFile checks a log exported to a file, from the first entry of all.
func VerifyFile(path string) (Verification, error) {
	f, err := os.Open(path)
	if err != nil {
		return Verification{}, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	var c chainCheck
	for sc.Scan() {
		if !c.next(sc.Bytes()) {
			return c.v, nil
		}
	}
	return c.v, sc.Err()
}
