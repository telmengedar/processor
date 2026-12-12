package process

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const controlStateDirectory = "/var/lib/processor/control-capture"
const tmpfsMagic = 0x01021994

func controlDirectory(path string, private bool, tmpfs bool) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, fmt.Errorf("path_refused")
	}
	fd, err := syscall.Open("/", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if part == "" {
			syscall.Close(fd)
			return nil, fmt.Errorf("path_refused")
		}
		next, openErr := syscall.Openat(fd, part, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		syscall.Close(fd)
		if openErr != nil {
			return nil, openErr
		}
		fd = next
	}
	file := os.NewFile(uintptr(fd), "control_directory")
	var stat syscall.Stat_t
	var fs syscall.Statfs_t
	if syscall.Fstat(fd, &stat) != nil || syscall.Fstatfs(fd, &fs) != nil || private && (stat.Uid != uint32(os.Geteuid()) || stat.Mode&07777 != 0700) || private && (fs.Type == tmpfsMagic) != tmpfs {
		file.Close()
		return nil, fmt.Errorf("directory_refused")
	}
	return file, nil
}

func readControlManifest(path string) ([]byte, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, fmt.Errorf("manifest_refused")
	}
	dir, err := controlDirectory(filepath.Dir(path), false, false)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	fd, err := syscall.Openat(int(dir.Fd()), filepath.Base(path), syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "control_manifest")
	defer file.Close()
	var stat syscall.Stat_t
	if syscall.Fstat(fd, &stat) != nil || stat.Mode&syscall.S_IFMT != syscall.S_IFREG || stat.Uid != uint32(os.Geteuid()) || stat.Mode&07777 != 0400 && stat.Mode&07777 != 0600 || stat.Nlink != 1 {
		return nil, fmt.Errorf("manifest_refused")
	}
	return io.ReadAll(io.LimitReader(file, 8193))
}

func controlExclusive(dir *os.File, name string) (*os.File, error) {
	fd, err := syscall.Openat(int(dir.Fd()), name, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "control_file")
	if err = file.Chmod(0600); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func openControlSink(m controlManifest) (events, status, directory *os.File, err error) {
	directory, err = controlDirectory(m.OutputDirectory, true, true)
	if err != nil {
		return
	}
	defer func() {
		if err != nil {
			if events != nil {
				events.Close()
			}
			if status != nil {
				status.Close()
			}
			directory.Close()
		}
	}()
	if m.StateDirectory == controlStateDirectory && !controlStateMounted() {
		err = fmt.Errorf("state_mount_refused")
		return
	}
	state, stateErr := controlDirectory(m.StateDirectory, true, false)
	if stateErr != nil {
		err = stateErr
		return
	}
	defer state.Close()
	marker, markerErr := controlExclusive(state, "armed-"+m.ArmingID)
	if markerErr != nil {
		err = markerErr
		return
	}
	_, err = marker.WriteString("armed\n")
	if err == nil {
		err = marker.Sync()
	}
	closeErr := marker.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = state.Sync()
	}
	if err != nil {
		return
	}
	events, err = controlExclusive(directory, "events.jsonl")
	if err != nil {
		return
	}
	status, err = controlExclusive(directory, "status.json")
	if err != nil {
		return
	}
	err = status.Truncate(controlStatusBytes)
	if err != nil {
		return
	}
	err = directory.Sync()
	return
}

func controlStateMounted() bool {
	file, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return false
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 5 && fields[4] == controlStateDirectory {
			return true
		}
	}
	return false
}
