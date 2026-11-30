//go:build !linux

package daemon

import (
	"fmt"
	"os"
)

func writeTaskControl(f *os.File,input string) error {
	return fmt.Errorf("managed task control requires Linux")
}
