package dstUtils

import (
	"bytes"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/service/dstConfig"
	"io/ioutil"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	textTemplate "text/template"
)

func EscapePath(path string) string {
	if runtime.GOOS == "windows" {
		return path
	}
	// 在这里添加需要转义的特殊字符
	escapedChars := []string{" ", "'", "(", ")"}
	for _, char := range escapedChars {
		path = strings.ReplaceAll(path, char, "\\"+char)
	}
	return path
}

func WorkshopIds(content string) []string {
	var workshopIds []string

	re := regexp.MustCompile(`["']workshop-\w[-\w+]*["']`)
	workshops := re.FindAllString(content, -1)

	for _, workshop := range workshops {
		workshop = workshop[1 : len(workshop)-1]
		split := strings.Split(workshop, "-")
		workshopId := strings.TrimSpace(split[1])
		workshopIds = append(workshopIds, workshopId)
	}
	return workshopIds
}

func DedicatedServerModsSetup(dstConfig dstConfig.DstConfig, modConfig string) error {
	return prepareMods(dstConfig, modConfig, fileUtils.WriteAtomic)
}
func StageModsSetup(batch *fileUtils.Batch, dstConfig dstConfig.DstConfig, modConfig string) error {
	return prepareMods(dstConfig, modConfig, batch.Stage)
}
func prepareMods(dstConfig dstConfig.DstConfig, modConfig string, write func(string, []byte) error) error {
	if modConfig != "" {
		modSetupPath := GetModSetup2(dstConfig)
		mods, err := fileUtils.ReadLnFile(modSetupPath)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		var newServerModSetup []string
		seen := make(map[string]bool)
		for _, line := range mods {
			seen[line] = true
		}
		for _, id := range WorkshopIds(modConfig) {
			line := "ServerModSetup(\"" + id + "\")"
			if !seen[line] {
				newServerModSetup = append(newServerModSetup, line)
				seen[line] = true
			}
		}
		if len(newServerModSetup) == 0 {
			return nil
		}
		if dstConfig.InstallDir() == "" {
			return os.ErrNotExist
		}
		if err := os.MkdirAll(filepath.Dir(modSetupPath), 0755); err != nil {
			return err
		}
		newServerModSetup = append(newServerModSetup, mods...)
		err = write(modSetupPath, []byte(strings.Join(newServerModSetup, "\n")+"\n"))
		if err != nil {
			return err
		}
	}
	return nil
}

func GetModSetup2(dstConfig dstConfig.DstConfig) string {
	return filepath.Join(dstConfig.InstallDir(), "mods", "dedicated_server_mods_setup.lua")
}

func ParseTemplate(templatePath string, data interface{}) string {

	// 读取文件内容
	content, err := ioutil.ReadFile(templatePath)
	if err != nil {
		panic(err)
	}

	// 创建模板对象
	tmpl, err := textTemplate.New("myTemplate").Parse(string(content))
	if err != nil {
		panic(err)
	}

	// 执行模板并保存结果到字符串
	buf := new(bytes.Buffer)
	err = tmpl.Execute(buf, data)
	if err != nil {
		panic(err)
	}
	return buf.String()

}
