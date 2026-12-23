package game

import (
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/levelConfig"
	"errors"
	"fmt"
	"sync"
)

type WindowProcess struct {
	dstConfig        dstConfig.Config
	cli              *ClusterContainer
	levelConfigUtils *levelConfig.LevelConfigUtils
}

func NewWindowProcess(dstConfig *dstConfig.Config, levelConfigUtils *levelConfig.LevelConfigUtils) *WindowProcess {
	return &WindowProcess{
		dstConfig:        *dstConfig,
		cli:              NewClusterContainer(),
		levelConfigUtils: levelConfigUtils,
	}
}

func (p *WindowProcess) SessionName(clusterName, levelName string) string {
	return clusterName + "_" + levelName
}

func (p *WindowProcess) Start(clusterName, levelName string) error {
	config, err := p.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return err
	}
	if dstConfig.PerformancePatchEnabled(config.Bin) {
		return fmt.Errorf("性能补丁仅支持 Linux x86-64")
	}
	return p.cli.StartLevel(clusterName, levelName, config.Bin, config.Steamcmd, config.InstallDir(), config.Ugc_directory, config.Persistent_storage_root, config.Conf_dir)
}

func (p *WindowProcess) Stop(clusterName, levelName string) error {
	return p.cli.StopLevel(clusterName, levelName)
}

func (p *WindowProcess) StartAll(clusterName string) error {
	if err := p.StopAll(clusterName); err != nil {
		return err
	}
	return p.eachLevel(clusterName, true)
}

func (p *WindowProcess) StopAll(clusterName string) error {
	return p.eachLevel(clusterName, false)
}

func (p *WindowProcess) eachLevel(cluster string, start bool) error {
	action := p.Stop
	if start {
		action = p.Start
	}
	config, err := p.levelConfigUtils.GetLevelConfig(cluster)
	if err != nil {
		return err
	}
	failures := make([]error, len(config.LevelList))
	var wg sync.WaitGroup
	for i, level := range config.LevelList {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					failures[i] = fmt.Errorf("%s: %v", level.File, r)
				}
			}()
			if err := action(cluster, level.File); err != nil {
				failures[i] = fmt.Errorf("%s: %w", level.File, err)
			}
		}()
	}
	wg.Wait()
	if start {
		return startAllResult(config.LevelList, failures)
	}
	return errors.Join(failures...)
}

func (p *WindowProcess) Status(clusterName, levelName string) (bool, error) {
	return p.cli.Status(clusterName, levelName), nil
}

func (p *WindowProcess) Command(clusterName, levelName, command string) error {
	return p.cli.Send(clusterName, levelName, command)
}

func (p *WindowProcess) PsAuxSpecified(clusterName, levelName string) DstPsAux {
	cpuUsage := p.cli.CpuUsage(clusterName, levelName)
	memUsage := p.cli.MemUsage(clusterName, levelName)
	dstPsAux := DstPsAux{}
	dstPsAux.RSS = fmt.Sprintf("%f", memUsage*1024)
	dstPsAux.CpuUage = fmt.Sprintf("%f", cpuUsage)
	return dstPsAux
}
