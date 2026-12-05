//go:build darwin

package agentcli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

type keychainStore struct{ service string }

func platformTokenStore() tokenStore {
	service := os.Getenv(keychainServiceEnv)
	if service == "" {
		service = keychainService
	}
	return keychainStore{service: service}
}

func (k keychainStore) load(account string) (string, error) {
	out, err := exec.Command("/usr/bin/security", "find-generic-password", "-s", k.service, "-a", account, "-w").Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 44 { // errSecItemNotFound
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("could not read the Famo token from the macOS Keychain: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// save passes the token on standard input so it never appears in a process list.
func (k keychainStore) save(account, token string) error {
	for _, value := range []string{k.service, account, token} {
		if strings.ContainsAny(value, "\"\\\n ") {
			return errors.New("unexpected characters in Keychain item")
		}
	}
	command := fmt.Sprintf("add-generic-password -U -s \"%s\" -a \"%s\" -l \"Famo agent access\" -w \"%s\"\n", k.service, account, token)
	cmd := exec.Command("/usr/bin/security", "-i")
	cmd.Stdin = strings.NewReader(command)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("could not save the Famo token in the macOS Keychain: %v %s", err, strings.TrimSpace(stderr.String()))
	}
	if saved, err := k.load(account); err != nil || saved != token {
		return errors.New("could not save the Famo token in the macOS Keychain")
	}
	return nil
}

func (k keychainStore) remove(account string) error {
	err := exec.Command("/usr/bin/security", "delete-generic-password", "-s", k.service, "-a", account).Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 44 {
		return nil
	}
	return err
}

func (keychainStore) describe() string { return "macOS Keychain" }
