package fileUtils

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

// WriteAtomic keeps the previous file if writing or syncing the replacement fails.
func WriteAtomic(path string, data []byte) error {
	mode := os.FileMode(0644)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".panel-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Batch stages configuration files beside their destinations before publishing
// any of them. The caller holds the live archive lock for the entire operation.
type Batch struct {
	files []replacement
}
type replacement struct {
	path, temp string
	exists     bool
}

func (b *Batch) Stage(path string, data []byte) error {
	mode := os.FileMode(0644)
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("配置文件无效: %s", path)
		}
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".panel-stage-*")
	if err != nil {
		return err
	}
	b.files = append(b.files, replacement{path, f.Name(), info != nil})
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func (b *Batch) Cleanup() {
	for _, file := range b.files {
		os.Remove(file.temp)
	}
}

func (b *Batch) Commit() error {
	var applied []replacement
	rollback := func(cause error) error {
		for i := len(applied) - 1; i >= 0; i-- {
			file := applied[i]
			var err error
			if file.exists {
				err = os.Rename(file.temp+".old", file.path)
			} else {
				err = os.Remove(file.path)
			}
			if err != nil {
				cause = errors.Join(cause, fmt.Errorf("回滚失败: %w", err))
			}
		}
		return cause
	}
	for _, file := range b.files {
		if file.exists {
			// Keep the live name readable until the single-file replacement.
			// Fall back to a copy on filesystems without hard links.
			if err := os.Link(file.path, file.temp+".old"); err != nil {
				original, readErr := os.ReadFile(file.path)
				if readErr != nil {
					return rollback(readErr)
				}
				info, statErr := os.Stat(file.path)
				if statErr != nil {
					return rollback(statErr)
				}
				if copyErr := os.WriteFile(file.temp+".old", original, info.Mode().Perm()); copyErr != nil {
					os.Remove(file.temp + ".old")
					return rollback(copyErr)
				}
			}
		}
		if err := os.Rename(file.temp, file.path); err != nil {
			if file.exists {
				os.Remove(file.temp + ".old")
			}
			return rollback(err)
		}
		applied = append(applied, file)
	}
	for _, file := range applied {
		if file.exists {
			if err := os.Remove(file.temp + ".old"); err != nil {
				log.Printf("清理配置暂存文件失败: %v", err)
			}
		}
	}
	return nil
}
