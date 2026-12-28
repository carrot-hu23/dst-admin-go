package update

import (
	"dst-admin-go/internal/service/dstConfig"
	"strings"
	"testing"
)

func TestGetBaseUpdateCmdForceInstallDirBeforeLogin(t *testing.T) {
	cmd := GetBaseUpdateCmd(dstConfig.DstConfig{
		Steamcmd:          "/app/steamcmd",
		Force_install_dir: "/app/dst-dedicated-server",
	})

	dirIdx := strings.Index(cmd, "+force_install_dir /app/dst-dedicated-server")
	loginIdx := strings.Index(cmd, "+login anonymous")
	updateIdx := strings.Index(cmd, "+app_update 343050")
	if dirIdx < 0 || loginIdx < 0 || updateIdx < 0 {
		t.Fatalf("unexpected update command: %q", cmd)
	}
	if dirIdx > loginIdx {
		t.Fatalf("+force_install_dir must come before +login, got: %q", cmd)
	}
	if loginIdx > updateIdx {
		t.Fatalf("+login must come before +app_update, got: %q", cmd)
	}
	if !strings.HasSuffix(cmd, " validate +quit") {
		t.Fatalf("expected validate +quit at end, got: %q", cmd)
	}
}

func TestGetBaseUpdateCmdBeta(t *testing.T) {
	cmd := GetBaseUpdateCmd(dstConfig.DstConfig{
		Steamcmd:          "/app/steamcmd",
		Force_install_dir: "/app/dst-dedicated-server",
		Beta:              1,
	})

	if !strings.HasPrefix(cmd, "+force_install_dir /app/dst-dedicated-server-beta +login anonymous") {
		t.Fatalf("unexpected beta update command: %q", cmd)
	}
	if !strings.Contains(cmd, "+app_update 343050 -beta updatebeta validate +quit") {
		t.Fatalf("missing beta flags in update command: %q", cmd)
	}
}
