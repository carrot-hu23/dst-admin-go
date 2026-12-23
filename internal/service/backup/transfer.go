package backup

import (
	archivezip "archive/zip"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"

	"dst-admin-go/internal/pkg/utils/zip"

	"github.com/gin-gonic/gin"
)

func (b *BackupService) DownloadBackup(c *gin.Context, cluster, name string) error {
	cfg, err := b.config(cluster)
	if err != nil {
		return err
	}
	path, err := backupFile(cfg.Backup, name)
	if err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return ErrInvalid
	}
	if _, err := archivezip.NewReader(file, info.Size()); err != nil {
		return fmt.Errorf("%w: 备份文件不是有效的 ZIP 压缩包", ErrInvalid)
	}
	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	http.ServeContent(c.Writer, c.Request, name, info.ModTime(), file)
	return nil
}

func stageUpload(file *multipart.FileHeader, dst string) error {
	src, err := file.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	if _, err := archivezip.NewReader(src, file.Size); err != nil {
		return fmt.Errorf("%w: %s 不是有效的 ZIP 压缩包", ErrInvalid, file.Filename)
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, src)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil && n != file.Size {
		return io.ErrUnexpectedEOF
	}
	return err
}

func (b *BackupService) UploadBackup(cluster string, files []*multipart.FileHeader) error {
	if len(files) == 0 {
		return fmt.Errorf("%w: 请通过 file 字段上传 ZIP 文件", ErrInvalid)
	}
	return b.WithArchiveLock(func() error {
		cfg, err := b.config(cluster)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(cfg.Backup, 0755); err != nil {
			return err
		}
		work, err := os.MkdirTemp(cfg.Backup, ".upload-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(work)
		paths := make([]string, 0, len(files))
		for _, file := range files {
			dst, err := newBackupPath(cfg.Backup, file.Filename)
			if err != nil {
				return err
			}
			if err := stageUpload(file, filepath.Join(work, file.Filename)); err != nil {
				return fmt.Errorf("上传 %s 失败: %w", file.Filename, err)
			}
			paths = append(paths, dst)
		}
		// Publish only after every part has been checked and written.
		for i, dst := range paths {
			if err := zip.Publish(filepath.Join(work, filepath.Base(dst)), dst); err != nil {
				for _, created := range paths[:i] {
					err = errors.Join(err, os.Remove(created))
				}
				return err
			}
		}
		return nil
	})
}
