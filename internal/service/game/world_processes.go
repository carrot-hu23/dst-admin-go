package game

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// LinuxWorldProcesses matches complete argv values rather than fixed ps columns.
func LinuxWorldProcesses(cluster string) (map[string]DstPsAux, error) {
	output, err := exec.Command("ps", "-eo", "pid=,pcpu=,pmem=,vsz=,rss=").Output()
	if err != nil {
		return nil, err
	}
	result := map[string]DstPsAux{}
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 5 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 0 {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", fields[0], "cmdline"))
		if err != nil {
			continue // A process may exit between the snapshot and this read.
		}
		args := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
		if len(args) > 1 && (filepath.Base(args[0]) == "box64" || filepath.Base(args[0]) == "box86") {
			args = args[1:]
		}
		switch filepath.Base(args[0]) {
		case "dontstarve_dedicated_server_nullrenderer", "dontstarve_dedicated_server_nullrenderer_x64", "dontstarve_dedicated_server_nullrenderer_x64_luajit":
		default:
			continue
		}
		var processCluster, shard string
		for i := 1; i+1 < len(args); i++ {
			switch args[i] {
			case "-cluster":
				processCluster = args[i+1]
				i++
			case "-shard":
				shard = args[i+1]
				i++
			}
		}
		if processCluster != cluster || shard == "" {
			continue
		}
		result[shard] = DstPsAux{pid: pid, CpuUage: fields[1], MemUage: fields[2], VSZ: fields[3], RSS: fields[4]}
	}
	return result, nil
}
