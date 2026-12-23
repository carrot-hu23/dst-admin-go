package levelConfig

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"text/template"

	"github.com/go-ini/ini"
)

// Missing optional fields use the historical defaults. Never substitute a
// default world for an unreadable file or for a malformed explicit value.
func ReadServerIni(path string, master bool) (ServerIni, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ServerIni{}, err
	}
	_, values, err := parseServerIni(data, master)
	if err != nil {
		return ServerIni{}, fmt.Errorf("server.ini: %w", err)
	}
	return values, nil
}

func parseServerIni(data []byte, master bool) (*ini.File, ServerIni, error) {
	cfg, err := ini.Load(data)
	if err != nil {
		return nil, ServerIni{}, err
	}
	values := NewCavesServerIni()
	values.Name = ""
	if master {
		values.ServerPort, values.Id, values.IsMaster = 10999, 10000, true
	}
	found := false
	for _, field := range []struct {
		section, name string
		dst           any
	}{
		{"NETWORK", "server_port", &values.ServerPort},
		{"SHARD", "is_master", &values.IsMaster},
		{"SHARD", "name", &values.Name},
		{"SHARD", "id", &values.Id},
		{"ACCOUNT", "encode_user_path", &values.EncodeUserPath},
		{"STEAM", "authentication_port", &values.AuthenticationPort},
		{"STEAM", "master_server_port", &values.MasterServerPort},
	} {
		section, err := cfg.GetSection(field.section)
		if err != nil || !section.HasKey(field.name) {
			continue
		}
		found = true
		key := section.Key(field.name)
		switch value := field.dst.(type) {
		case *uint:
			var n uint64
			n, err = strconv.ParseUint(key.String(), 10, strconv.IntSize)
			*value = uint(n)
		case *bool:
			*value, err = key.Bool()
		case *string:
			*value = key.String()
		}
		if err != nil {
			return nil, ServerIni{}, fmt.Errorf("[%s] %s 无效: %w", field.section, field.name, err)
		}
	}
	if !found {
		return nil, ServerIni{}, fmt.Errorf("没有可识别的世界配置")
	}
	return cfg, values, nil
}

func serverIniBytes(dir string, next ServerIni, create bool) ([]byte, error) {
	var out bytes.Buffer
	if create {
		tmpl, err := template.ParseFiles("./static/template/server.ini")
		if err != nil {
			return nil, err
		}
		err = tmpl.Execute(&out, next)
		return out.Bytes(), err
	}

	data, err := os.ReadFile(filepath.Join(dir, "server.ini"))
	if err != nil {
		return nil, err
	}
	cfg, prev, err := parseServerIni(data, filepath.Base(dir) == "Master")
	if err != nil {
		return nil, err
	}
	// Preserve comments, extra settings and absent optional fields on a mod save.
	if prev == next {
		return data, nil
	}
	set := func(section, key string, before, after any) {
		if before != after {
			cfg.Section(section).Key(key).SetValue(fmt.Sprint(after))
		}
	}
	set("NETWORK", "server_port", prev.ServerPort, next.ServerPort)
	set("SHARD", "is_master", prev.IsMaster, next.IsMaster)
	set("SHARD", "name", prev.Name, next.Name)
	set("SHARD", "id", prev.Id, next.Id)
	set("ACCOUNT", "encode_user_path", prev.EncodeUserPath, next.EncodeUserPath)
	set("STEAM", "authentication_port", prev.AuthenticationPort, next.AuthenticationPort)
	set("STEAM", "master_server_port", prev.MasterServerPort, next.MasterServerPort)
	_, err = cfg.WriteTo(&out)
	return out.Bytes(), err
}
