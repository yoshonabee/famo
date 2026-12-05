//go:build !darwin

package agentcli

import "errors"

type unsupportedStore struct{}

func platformTokenStore() tokenStore { return unsupportedStore{} }

func (unsupportedStore) load(string) (string, error) { return "", nil }

func (unsupportedStore) save(string, string) error {
	return errors.New("no credential store is available on this platform; set " + tokenEnv + " instead")
}

func (unsupportedStore) remove(string) error { return nil }

func (unsupportedStore) describe() string { return "none" }
