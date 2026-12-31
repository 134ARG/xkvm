package confparser

import (
	"testing"

	"github.com/134ARG/xkvm/internal/network/types"
	"github.com/guregu/null/v6"
)

func TestNetworkDefaults(t *testing.T) {
	var cfg types.NetworkConfig
	if err := SetDefaultsAndValidate(&cfg); err != nil || cfg.IPv4Mode.String != "dhcp" {
		t.Fatal(cfg.IPv4Mode, err)
	}
	cfg.IPv4Mode = null.StringFrom("static")
	if SetDefaultsAndValidate(&cfg) == nil {
		t.Fatal("accepted static IPv4 without an address")
	}
}
