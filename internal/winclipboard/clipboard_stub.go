//go:build !windows

package winclipboard

import "fmt"

func Text() (string, error) {
	return "", fmt.Errorf("clipboard helper requires windows")
}

func SetText(string) error {
	return fmt.Errorf("clipboard helper requires windows")
}
