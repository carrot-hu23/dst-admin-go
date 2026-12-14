package flpatch

import (
	"bytes"
	"debug/elf"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

const metadataSection = ".fl_patch_metadata"
const maxMetadata = 1 << 20

// Metadata v1 is data supplied by the patch library, never executable panel code.
type Metadata struct {
	FormatVersion int               `json:"format_version"`
	DefaultConfig string            `json:"default_config"`
	Schema        []Field           `json:"schema"`
	Aliases       map[string]string `json:"aliases,omitempty"`
	RetiredKeys   []string          `json:"retired_keys,omitempty"`
	Source        string            `json:"-"`
}

func libraryMetadata(path string) (Metadata, error) {
	empty := Metadata{Source: "none", Schema: []Field{}}
	f, err := elf.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	defer f.Close()
	section := f.Section(metadataSection)
	if section == nil {
		return empty, nil // Installation remains available for older libraries.
	}
	if section.Size == 0 || section.Size > maxMetadata || section.Flags&elf.SHF_COMPRESSED != 0 {
		return empty, fmt.Errorf("补丁配置元数据大小或格式无效")
	}
	data, err := section.Data()
	if err != nil {
		return empty, err
	}
	data = bytes.TrimSuffix(data, []byte{0})
	var result Metadata
	if err = json.Unmarshal(data, &result); err != nil {
		return empty, fmt.Errorf("补丁配置元数据不是有效 JSON: %w", err)
	}
	if err = result.validate(); err != nil {
		return empty, fmt.Errorf("补丁配置元数据无效: %w", err)
	}
	result.Source = "patch"
	return result, nil
}

var fieldKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func (m Metadata) validate() error {
	if m.FormatVersion != 1 {
		return fmt.Errorf("不支持 format_version=%d，请更新面板", m.FormatVersion)
	}
	if !validText(m.DefaultConfig) || strings.TrimSpace(m.DefaultConfig) == "" || len(m.Schema) == 0 || len(m.Schema) > 256 {
		return fmt.Errorf("默认配置或字段数量无效")
	}
	keys := map[string]bool{}
	for _, field := range m.Schema {
		if !fieldKeyPattern.MatchString(field.Key) || len(field.Key) > 128 || keys[field.Key] || field.Label == "" || len(field.Label) > 256 || len(field.Description) > 4096 {
			return fmt.Errorf("字段 %s 的名称或说明无效", field.Key)
		}
		keys[field.Key] = true
		if field.Type != "bool" && field.Type != "number" && field.Type != "text" {
			return fmt.Errorf("字段 %s 的类型不支持", field.Key)
		}
		if field.Group != "global" && field.Group != "native" && field.Group != "lua" && field.Group != "advanced" {
			return fmt.Errorf("字段 %s 的分组无效", field.Key)
		}
		if field.Category != "" && field.Category != "unchanged" && field.Category != "behavior" && field.Category != "advanced" || field.Placement != "" && field.Placement != "top" {
			return fmt.Errorf("字段 %s 的展示分组无效", field.Key)
		}
		if field.Min != nil && field.Max != nil && *field.Min > *field.Max || len(field.Options) > 128 {
			return fmt.Errorf("字段 %s 的取值范围无效", field.Key)
		}
		if !validFieldValue(field, field.Default) {
			return fmt.Errorf("字段 %s 的默认值无效", field.Key)
		}
		options := map[string]bool{}
		for _, option := range field.Options {
			if field.Type != "text" || !validFieldValue(field, option.Value) || options[option.Value] || option.Label == "" || len(option.Label) > 256 {
				return fmt.Errorf("字段 %s 的选项无效", field.Key)
			}
			options[option.Value] = true
		}
		if len(options) != 0 && !options[field.Default] {
			return fmt.Errorf("字段 %s 的默认值不在选项内", field.Key)
		}
	}
	for alias, target := range m.Aliases {
		if !fieldKeyPattern.MatchString(alias) || !keys[target] || keys[alias] {
			return fmt.Errorf("别名 %s 无效", alias)
		}
	}
	for _, key := range m.RetiredKeys {
		if !fieldKeyPattern.MatchString(key) || keys[key] || m.Aliases[key] != "" {
			return fmt.Errorf("退役配置项 %s 无效", key)
		}
	}
	values, err := validateConfig(m.DefaultConfig, m)
	if err != nil {
		return fmt.Errorf("默认配置: %w", err)
	}
	for _, field := range m.Schema {
		if value, ok := values[field.Key]; ok && value != field.Default {
			return fmt.Errorf("字段 %s 的默认值与模板不一致", field.Key)
		}
	}
	return nil
}
