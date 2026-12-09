//go:build !linux

package daemon

import (
	"fmt"
	"os"
)

func writeTaskControl(f *os.File,input string) error {
	return fmt.Errorf("managed task control requires Linux")
}

func writePrivateChunk(f *os.File,data []byte) (int,error) {
	return 0,fmt.Errorf("private machine transport requires Linux")
}
