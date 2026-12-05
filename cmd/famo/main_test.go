package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestCheckListenAddr(t *testing.T) {
	for _, tc := range []struct {
		addr        string
		allowRemote bool
		wantErr     bool
		wantWarn    bool
	}{
		{"127.0.0.1:8787", false, false, false},
		{"[::1]:8787", false, false, false},
		{"127.0.0.1:0", true, false, false},
		{"0.0.0.0:8787", false, true, false},
		{":8787", false, true, false},
		{"[::]:8787", false, true, false},
		{"192.168.1.5:8787", false, true, false},
		{"localhost:8787", false, false, false},
		{"not-an-address", false, true, false},
		{"0.0.0.0:8787", true, false, true},
		{":8787", true, false, true},
	} {
		var warn bytes.Buffer
		err := checkListenAddr(tc.addr, tc.allowRemote, &warn)
		if (err != nil) != tc.wantErr {
			t.Errorf("%+v: err = %v", tc, err)
		}
		if got := strings.Contains(warn.String(), "WARNING"); got != tc.wantWarn {
			t.Errorf("%+v: warning = %q", tc, warn.String())
		}
	}
}
