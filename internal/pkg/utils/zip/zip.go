package zip

import (
	"archive/zip"
	"errors"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Zip publishes only a complete archive, without overwriting an existing backup.
func Zip(sourceDir, targetZip string) error {
	tmp, err := os.CreateTemp(filepath.Dir(targetZip), ".backup-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	w := zip.NewWriter(tmp)
	err = filepath.WalkDir(sourceDir, func(name string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return errors.New("存档包含链接或特殊文件: " + name)
		}
		rel, err := filepath.Rel(filepath.Dir(sourceDir), name)
		if err != nil {
			return err
		}
		entry := filepath.ToSlash(rel)
		if d.IsDir() {
			_, err = w.Create(entry + "/")
			return err
		}
		file, err := os.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		dst, err := w.Create(entry)
		if err != nil {
			return err
		}
		_, err = io.Copy(dst, file)
		return err
	})
	if closeErr := w.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return Publish(tmp.Name(), targetZip)
}

// Publish moves a completed ZIP without overwriting a backup. On volumes
// without hard links, reserve the destination exclusively before renaming.
func Publish(src, dst string) error {
	if err := os.Link(src, dst); err == nil {
		if err := os.Remove(src); err != nil {
			return errors.Join(err, os.Remove(dst))
		}
		return nil
	} else if os.IsExist(err) {
		return err
	}
	reservation, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := reservation.Close(); err != nil {
		return errors.Join(err, os.Remove(dst))
	}
	if err := os.Rename(src, dst); err != nil {
		return errors.Join(err, os.Remove(dst))
	}
	return nil
}

func Unzip(zipFile, destDir string) error {
	reader, err := zip.OpenReader(zipFile)
	if err != nil {
		return err
	}
	defer reader.Close()

	for _, file := range reader.File {
		path := filepath.Join(destDir, file.Name)

		if file.FileInfo().IsDir() {
			err = os.MkdirAll(path, os.ModePerm)
			if err != nil {
				return err
			}
			continue
		}

		err = os.MkdirAll(filepath.Dir(path), os.ModePerm)
		if err != nil {
			return err
		}

		zipEntry, err := file.Open()
		if err != nil {
			return err
		}
		defer zipEntry.Close()

		targetFile, err := os.Create(path)
		if err != nil {
			return err
		}
		defer targetFile.Close()

		_, err = io.Copy(targetFile, zipEntry)
		if err != nil {
			return err
		}
	}

	return nil
}

// Unzip3 extracts one cluster into a private, empty staging directory.
func Unzip3(source, destination string) error {
	reader, err := zip.OpenReader(source)
	if err != nil {
		return err
	}
	defer reader.Close()
	names := make([]string, len(reader.File))
	var root string
	found := false
	for i, f := range reader.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		if name == "" || strings.HasPrefix(name, "/") || strings.ContainsAny(name, ":\x00") ||
			strings.Contains("/"+name+"/", "/../") || !filepath.IsLocal(filepath.FromSlash(name)) {
			return errors.New("压缩包包含无效路径")
		}
		if !f.Mode().IsRegular() && !f.Mode().IsDir() {
			return errors.New("压缩包包含链接或特殊文件")
		}
		name = path.Clean(name)
		names[i] = name
		if path.Base(name) == "cluster.ini" && !f.Mode().IsDir() {
			if found {
				return errors.New("压缩包中存在多个 cluster.ini")
			}
			found = true
			root = strings.TrimSuffix(name, "cluster.ini")
		}
	}
	if !found {
		return errors.New("压缩包中缺少 cluster.ini 文件")
	}
	for i, f := range reader.File {
		name := names[i]
		if f.Mode().IsDir() && (name == "." || strings.HasPrefix(root, name+"/")) {
			continue
		}
		rel, ok := strings.CutPrefix(name, root)
		if !ok || rel == "" || rel == "." {
			return errors.New("压缩包包含集群目录外的文件")
		}
		target := filepath.Join(destination, filepath.FromSlash(rel))
		if f.Mode().IsDir() {
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
			continue
		}
		if err := extractFile(f, target); err != nil {
			return err
		}
	}
	return nil
}

func extractFile(f *zip.File, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	// Reading through EOF checks the ZIP entry's size and CRC.
	_, err = io.Copy(out, src)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return err
}

func Unzip2(zipFile, destDir, newName string) error {
	r, err := zip.OpenReader(zipFile)
	if err != nil {
		log.Println(err)
		return err
	}
	defer r.Close()

	for _, f := range r.File {

		if f.Name == "" {
			continue
		}

		parts := strings.Split(f.Name, string(filepath.Separator)) // 使用路径分隔符拆分路径
		extractedFilePath := ""
		if newName == parts[0] {
			parts = parts[1:]                  // 去掉第一个部分，即一级目录
			newPath := filepath.Join(parts...) // 组合新的路径
			// 构建解压后的文件路径
			extractedFilePath = filepath.Join(destDir, newName, newPath)
		} else {
			extractedFilePath = filepath.Join(destDir, newName, f.Name)
		}

		log.Println(">>> ", f.Name, extractedFilePath)
		if f.FileInfo().IsDir() {
			// 创建目录
			os.MkdirAll(extractedFilePath, os.ModePerm)
			continue
		}

		// 创建解压后的文件
		if err := os.MkdirAll(filepath.Dir(extractedFilePath), os.ModePerm); err != nil {
			return err
		}
		outFile, err := os.OpenFile(extractedFilePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, f.Mode())
		if err != nil {
			log.Println(err)
			return err
		}
		defer outFile.Close()

		// 打开压缩文件中的文件
		rc, err := f.Open()
		if err != nil {
			log.Println(err)
			return err
		}
		defer rc.Close()

		// 将压缩文件中的内容复制到解压文件中
		_, err = io.Copy(outFile, rc)
		if err != nil {
			log.Println(err)
			return err
		}
	}

	return nil
}
