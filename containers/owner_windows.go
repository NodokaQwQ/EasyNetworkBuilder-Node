package containers

import "os"

func retainOwner(_ *os.File, _ os.FileInfo) error { return nil }
