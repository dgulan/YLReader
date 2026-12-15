//go:build !linux

package storage

import (
	"errors"
	"os"
)

func V2StorageLease(_ string, _ bool) (*os.File, error) {
	return nil, errors.New("v2 local-volume maintenance requires Linux")
}
func V2PublishLocal(_ *os.File, _ string) error {
	return errors.New("v2 local-volume publication requires Linux")
}
