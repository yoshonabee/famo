//go:build darwin && !ios

package desktop

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/oauth2"
)

// DriveBackup is only bound to the native desktop UI, outside the Agent API.
type DriveBackup struct {
	dbPath  string
	client  driveClient
	backend *Backend
	mu      sync.Mutex
}

var errDriveBusy = errors.New("Google Drive 正在處理另一項操作")

func (*DriveBackup) Connected() (bool, error) {
	credentials, err := loadDriveCredentials()
	return credentials.RefreshToken != "", err
}

func (b *DriveBackup) Connect(ctx context.Context) (bool, error) {
	if !b.mu.TryLock() {
		return false, errDriveBusy
	}
	defer b.mu.Unlock()
	app := application.Get()
	dialog := app.Dialog.OpenFile().
		SetTitle("選擇 Google 桌面 OAuth 用戶端 JSON").
		AddFilter("OAuth 用戶端 JSON", "*.json").
		CanChooseFiles(true)
	if window, ok := app.Window.GetByName("famo"); ok {
		dialog.AttachToWindow(window)
	}
	path, err := dialog.PromptForSingleSelection()
	if err != nil || path == "" {
		return false, err
	}
	credentials, err := readDriveCredentials(path)
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	credentials, err = b.client.authorize(ctx, credentials, app.Browser.OpenURL)
	if err != nil {
		return false, err
	}
	if ctx.Err() != nil {
		return false, driveContextError(ctx)
	}
	if err := saveDriveCredentials(credentials); err != nil {
		return false, err
	}
	return true, nil
}

func (b *DriveBackup) Disconnect() error {
	if !b.mu.TryLock() {
		return errDriveBusy
	}
	defer b.mu.Unlock()
	return clearDriveCredentials()
}

func (b *DriveBackup) Backup(ctx context.Context) (DriveBackupResult, error) {
	if !b.mu.TryLock() {
		return DriveBackupResult{}, errDriveBusy
	}
	defer b.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	token, err := b.accessToken(ctx)
	if err != nil {
		return DriveBackupResult{}, err
	}
	return b.client.backup(ctx, token, b.dbPath)
}

// List returns the backups Famo created in Drive, newest first.
func (b *DriveBackup) List(ctx context.Context) (DriveBackupList, error) {
	if !b.mu.TryLock() {
		return DriveBackupList{}, errDriveBusy
	}
	defer b.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	token, err := b.accessToken(ctx)
	if err != nil {
		return DriveBackupList{}, err
	}
	backups, err := b.client.list(ctx, token)
	if err != nil {
		return DriveBackupList{}, err
	}
	return DriveBackupList{Backups: backups, SyncEnabled: b.backend.SyncConfigured()}, nil
}

// Restore replaces the local database with a Drive backup. It makes a local
// safety copy first and leaves the current data untouched on any failure.
func (b *DriveBackup) Restore(ctx context.Context, id string) (RestoreOutcome, error) {
	if !b.mu.TryLock() {
		return RestoreOutcome{}, errDriveBusy
	}
	defer b.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	token, err := b.accessToken(ctx)
	if err != nil {
		return RestoreOutcome{}, err
	}
	return b.client.restore(ctx, token, id, b.backend)
}

// accessToken refreshes the stored authorization. The caller holds b.mu.
func (b *DriveBackup) accessToken(ctx context.Context) (*oauth2.Token, error) {
	credentials, err := loadDriveCredentials()
	if err != nil {
		return nil, err
	}
	if credentials.RefreshToken == "" {
		return nil, errors.New("請先授權 Famo 存取 Google Drive")
	}
	token, err := b.client.refresh(ctx, credentials)
	if err != nil {
		return nil, err
	}
	if token.RefreshToken != "" && token.RefreshToken != credentials.RefreshToken {
		credentials.RefreshToken = token.RefreshToken
		if err := saveDriveCredentials(credentials); err != nil {
			return nil, err
		}
	}
	return token, nil
}
