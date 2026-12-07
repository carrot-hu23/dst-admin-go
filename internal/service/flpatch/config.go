package flpatch

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Field struct {
	Key         string   `json:"key"`
	Group       string   `json:"group"`
	Type        string   `json:"type"`
	Label       string   `json:"label"`
	Default     string   `json:"default"`
	Description string   `json:"description,omitempty"`
	Category    string   `json:"category,omitempty"`
	Recommended *bool    `json:"recommended,omitempty"`
	Placement   string   `json:"placement,omitempty"`
	Min         *uint32  `json:"min,omitempty"`
	Max         *uint32  `json:"max,omitempty"`
	Options     []Option `json:"options,omitempty"`
	Readonly    bool     `json:"readonly,omitempty"`
	Secret      bool     `json:"secret,omitempty"`
	OmitIfEmpty bool     `json:"omit_if_empty,omitempty"`
}

type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

func validText(text string) bool {
	return len(text) <= 128*1024 && utf8.ValidString(text) && !strings.ContainsRune(text, '\x00')
}

// validateConfig follows the patch's key/value grammar. The CPU filename is
// deliberately fixed: the panel never reads or writes a user-supplied path.
func validateConfig(text string, metadata Metadata) (map[string]string, error) {
	if !validText(text) {
		return nil, fmt.Errorf("配置必须是 UTF-8 文本，且不超过 128 KiB")
	}
	schema := map[string]Field{}
	for _, field := range metadata.Schema {
		schema[field.Key] = field
	}
	retired := map[string]bool{}
	for _, key := range metadata.RetiredKeys {
		retired[key] = true
	}
	seen := map[string]bool{}
	values := map[string]string{}
	for i, line := range strings.Split(text, "\n") {
		if len(line) >= 1023 {
			return nil, fmt.Errorf("第 %d 行过长", i+1)
		}
		line = strings.TrimSpace(strings.SplitN(line, "#", 2)[0])
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if canonical, ok := metadata.Aliases[key]; ok {
			key = canonical
		}
		if !ok || seen[key] {
			return nil, fmt.Errorf("第 %d 行格式错误或配置项重复", i+1)
		}
		seen[key] = true
		valid := false
		field, known := schema[key]
		switch {
		case strings.HasPrefix(key, "migration_host."):
			id, err := strconv.ParseUint(strings.TrimPrefix(key, "migration_host."), 10, 32)
			canonical := "migration_host." + strconv.FormatUint(id, 10)
			valid = err == nil && id > 0 && validHost(value) && (canonical == key || !seen[canonical])
			seen[canonical] = true
		case key == "migration_host":
			valid = validHost(value)
		case key == "klei_proxy_url":
			valid = validProxy(value)
		case key == "cpu_affinity_config":
			valid = value == cpuName
		case key == "cache_manager_shard":
			valid = len(value) < 256 && value != "." && !strings.Contains(value, "..") && !strings.ContainsAny(value, "/\\")
		case known:
			valid = validFieldValue(field, value)
		case retired[key]:
			valid = value == "true" || value == "false" || value == "1" || value == "0"
		}
		if valid && known && len(field.Options) != 0 {
			valid = false
			for _, option := range field.Options {
				if value == option.Value {
					valid = true
					break
				}
			}
		}
		if !valid {
			if key == "cpu_affinity_config" {
				return nil, fmt.Errorf("CPU 配置文件必须为 %s", cpuName)
			}
			return nil, fmt.Errorf("第 %d 行配置项 %s 无效", i+1, key)
		}
		values[key] = value
	}
	return values, nil
}

func validFieldValue(field Field, value string) bool {
	switch field.Type {
	case "bool":
		return value == "true" || value == "false" || value == "1" || value == "0"
	case "number":
		n, err := strconv.ParseUint(value, 10, 32)
		return err == nil && (field.Min == nil || n >= uint64(*field.Min)) && (field.Max == nil || n <= uint64(*field.Max))
	case "text":
		return len(value) < 1023 && !strings.ContainsAny(value, "\r\n\x00#")
	}
	return false
}

func validHost(host string) bool {
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	for i, label := range strings.Split(host, ".") {
		if label == "" {
			return i > 0 && strings.HasSuffix(host, ".") && i == len(strings.Split(host, "."))-1
		}
		if len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func validProxy(value string) bool {
	if value == "" {
		return true
	}
	if len(value) >= 768 {
		return false
	}
	for _, c := range value {
		if c <= 32 || c >= 127 || c == '\\' {
			return false
		}
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" && u.Scheme != "socks5h") || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	if u.User != nil && u.User.String() == "" {
		return false
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil || host == "" {
		return false
	}
	if net.ParseIP(host) == nil && !validHost(host) {
		return false
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n > 0
}

func boolValue(values map[string]string, key string, fallback bool) bool {
	value, ok := values[key]
	if !ok {
		return fallback
	}
	return value == "true" || value == "1"
}
