package safefile

import "golang.org/x/sys/unix"

// searchDirectory opens a directory to pass through, which needs search
// permission but not read permission. It is O_SEARCH from <sys/fcntl.h>
// (O_EXEC | O_DIRECTORY), which x/sys/unix doesn't define.
const searchDirectory = 0x40000000 | unix.O_DIRECTORY
