package safefile

import "golang.org/x/sys/unix"

// searchDirectory opens a directory to pass through, which needs search
// permission but not read permission.
const searchDirectory = unix.O_PATH | unix.O_DIRECTORY
