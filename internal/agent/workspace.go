package agent

import (
	"net"
	"os"
	"path/filepath"
)

const InstanceHeader = "X-Famo-Instance-ID"

type APIInfo struct {
	Version    int    `json:"version"`
	URL        string `json:"url"`
	PID        int    `json:"pid"`
	InstanceID string `json:"instance_id"`
}

type Workspace struct {
	Dir    string `json:"dir"`
	Prompt string `json:"prompt"`
}

func IsLoopbackHost(host string) bool {
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}

// IsLoopbackListenAddr reports whether addr is a host:port whose host is a
// loopback IP literal or "localhost", so listening on it is reachable only from
// this machine. Empty hosts (":8787") and wildcard addresses are not loopback.
func IsLoopbackListenAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func DefaultAPIInfoPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "Famo", "agent-api.json"), nil
}
