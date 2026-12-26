package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/adapters/sqlstore"
	"github.com/KazuhaHub/passwall-sub-panel/internal/config"
	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

// The node service must know which core a server's inbounds are compiled for:
// unbound, it would take any inbound, and one the core refuses stops the whole
// server from updating.
func TestInboundsAreJudgedByTheServersCore(t *testing.T) {
	ctx := t.Context()
	directory := t.TempDir()
	a, err := Build(ctx, &config.Config{
		Listen: "127.0.0.1:0", JWTSecret: strings.Repeat("j", 48), EncryptionKey: strings.Repeat("e", 48),
		ConfigDir: filepath.Join(directory, "config"), DataDir: filepath.Join(directory, "data"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := a.Shutdown(shutdownCtx); err != nil {
			t.Error(err)
		}
		sqlstore.ConfigureSecretKey("")
	})
	native := &domain.XUIPanel{Name: "wired-native", Kind: domain.PanelKindPSP, URL: "psp://agt_wired_core"}
	agent := &domain.NodeAgent{AgentID: "agt_wired_core", Epoch: 1, CredentialSHA256: strings.Repeat("a", 64), DesiredCoreEngine: domain.NodeCoreSingBox, DesiredCoreVersion: "1.14.0"}
	if err := a.repos.NativeAgentProvisioning.Create(ctx, native, agent); err != nil {
		t.Fatal(err)
	}
	n := &domain.Node{PanelID: native.ID, DisplayName: "n", Region: "JP", ServerAddress: "n.example.com"}
	err = a.node.CreateInbound(ctx, n, ports.InboundSpec{Protocol: "vless", Port: 443, Settings: `{}`, StreamSettings: `{"network":"xhttp"}`})
	var coded *domain.CodedValidationError
	if !errors.As(err, &coded) || coded.Code != domain.CodeInboundNetworkUnsupported || coded.Params["core"] != "sing-box" {
		t.Fatalf("err = %v", err)
	}
}
