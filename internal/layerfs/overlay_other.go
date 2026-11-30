//go:build !linux

package layerfs

func defaultFS() (FS, error) { return Copy{}, nil }

func openOverlay() (FS, error) { return nil, ErrUnsupported }
