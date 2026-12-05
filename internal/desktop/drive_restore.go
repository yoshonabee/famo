package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

const (
	driveFilesURL       = "https://www.googleapis.com/drive/v3/files"
	driveListPageSize   = 100
	driveListMaxPages   = 5
	driveDownloadLimit  = 1 << 30
	driveDownloadHops   = 3
	driveBackupNamePart = "famo-backup-"
)

var (
	driveBackupName = regexp.MustCompile(`^famo-backup-[0-9A-Za-z.-]+\.db$`)
	infoPlistRegexp = regexp.MustCompile(`<key>CFBundleShortVersionString</key>\s*<string>([^<]+)</string>`)
)

// DriveBackupFile is one backup that Famo created in the user's Drive.
type DriveBackupFile struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	CreatedAt  string `json:"created_at"`
	AppVersion string `json:"app_version"` // Empty for backups made before versions were recorded.
}

// DriveBackupList is what the restore dialog needs to open.
type DriveBackupList struct {
	Backups     []DriveBackupFile `json:"backups"`
	SyncEnabled bool              `json:"sync_enabled"`
}

// appVersion reads the bundle version next to the executable, or "dev".
func appVersion() string {
	exe, err := os.Executable()
	if err != nil {
		return "dev"
	}
	return versionFromInfoPlist(filepath.Join(filepath.Dir(exe), "..", "Info.plist"))
}

func versionFromInfoPlist(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return "dev"
	}
	if match := infoPlistRegexp.FindSubmatch(data); match != nil {
		return strings.TrimSpace(string(match[1]))
	}
	return "dev"
}

func (c driveClient) filesEndpoint() string {
	if c.filesURL != "" {
		return c.filesURL
	}
	return driveFilesURL
}

// list returns the Famo backups visible to the drive.file scope, newest first.
func (c driveClient) list(ctx context.Context, token *oauth2.Token) ([]DriveBackupFile, error) {
	backups := []DriveBackupFile{}
	pageToken := ""
	for page := 0; page < driveListMaxPages; page++ {
		endpoint, err := url.Parse(c.filesEndpoint())
		if err != nil {
			return nil, err
		}
		query := endpoint.Query()
		query.Set("q", fmt.Sprintf("trashed=false and mimeType='%s' and name contains '%s'", driveMIME, driveBackupNamePart))
		query.Set("orderBy", "createdTime desc")
		query.Set("pageSize", strconv.Itoa(driveListPageSize))
		query.Set("spaces", "drive")
		query.Set("fields", "nextPageToken,files(id,name,size,createdTime,appProperties)")
		if pageToken != "" {
			query.Set("pageToken", pageToken)
		}
		endpoint.RawQuery = query.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
		if err != nil {
			return nil, err
		}
		token.SetAuthHeader(req)
		res, err := c.http.Do(req)
		if err != nil {
			return nil, driveRequestError(ctx, 0)
		}
		var body struct {
			NextPageToken string `json:"nextPageToken"`
			Files         []struct {
				ID            string            `json:"id"`
				Name          string            `json:"name"`
				Size          string            `json:"size"`
				CreatedTime   string            `json:"createdTime"`
				AppProperties map[string]string `json:"appProperties"`
			} `json:"files"`
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			return nil, driveRequestError(ctx, res.StatusCode)
		}
		err = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&body)
		res.Body.Close()
		if err != nil {
			return nil, errors.New("Google Drive 回傳無法辨識的備份清單")
		}
		for _, file := range body.Files {
			if !driveFileID.MatchString(file.ID) || !driveBackupName.MatchString(file.Name) {
				continue
			}
			size, _ := strconv.ParseInt(file.Size, 10, 64)
			created, err := time.Parse(time.RFC3339, file.CreatedTime)
			if err != nil {
				continue
			}
			backups = append(backups, DriveBackupFile{
				ID: file.ID, Name: file.Name, Size: size,
				CreatedAt:  created.UTC().Format(time.RFC3339),
				AppVersion: file.AppProperties["famoVersion"],
			})
		}
		if body.NextPageToken == "" {
			break
		}
		pageToken = body.NextPageToken
	}
	sort.SliceStable(backups, func(i, j int) bool { return backups[i].CreatedAt > backups[j].CreatedAt })
	return backups, nil
}

// download saves a backup into a new private temp file inside dir, so that a
// later rename onto the database stays on one filesystem. The caller removes
// the file on failure.
func (c driveClient) download(ctx context.Context, token *oauth2.Token, id, dir string) (string, error) {
	if !driveFileID.MatchString(id) {
		return "", errors.New("無效的備份識別碼")
	}
	endpoint, err := url.Parse(c.filesEndpoint())
	if err != nil {
		return "", err
	}
	origin := endpoint
	endpoint = endpoint.JoinPath(id)
	endpoint.RawQuery = url.Values{"alt": {"media"}}.Encode()
	target := endpoint.String()
	var res *http.Response
	for hop := 0; ; hop++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return "", err
		}
		// Only the original host receives the access token.
		if req.URL.Host == origin.Host {
			token.SetAuthHeader(req)
		}
		res, err = c.http.Do(req)
		if err != nil {
			return "", driveRequestError(ctx, 0)
		}
		if res.StatusCode < 300 || res.StatusCode >= 400 {
			break
		}
		location, err := res.Location()
		res.Body.Close()
		if err != nil || hop >= driveDownloadHops || location.Scheme != "https" || !googleHost(location.Hostname()) {
			return "", errors.New("Google Drive 回傳無效的下載位址")
		}
		target = location.String()
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNotFound:
		return "", errors.New("找不到這份備份，可能已被刪除")
	case res.StatusCode != http.StatusOK:
		return "", driveDownloadError(ctx, res.StatusCode)
	case res.ContentLength > driveDownloadLimit:
		return "", errors.New("備份檔案過大，無法還原")
	}
	file, err := os.CreateTemp(dir, ".famo-restore-*.db")
	if err != nil {
		return "", fmt.Errorf("無法建立暫存檔：%w", err)
	}
	n, err := io.Copy(file, io.LimitReader(res.Body, driveDownloadLimit+1))
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil && n > driveDownloadLimit {
		err = errors.New("備份檔案過大，無法還原")
	} else if err != nil && ctx.Err() != nil {
		err = driveContextError(ctx)
	} else if err != nil {
		err = fmt.Errorf("下載備份失敗：%w", err)
	}
	if err != nil {
		os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

func googleHost(host string) bool {
	for _, suffix := range []string{".googleapis.com", ".googleusercontent.com"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func driveDownloadError(ctx context.Context, status int) error {
	if ctx.Err() != nil {
		return driveContextError(ctx)
	}
	switch status {
	case http.StatusUnauthorized:
		return errors.New("Google Drive 授權已失效，請重新授權")
	case http.StatusForbidden:
		return errors.New("Google Drive 拒絕下載，請確認授權與 Drive API 設定")
	default:
		return fmt.Errorf("Google Drive 下載失敗（HTTP %d），請重試", status)
	}
}

// restore downloads one backup and replaces the database with it.
func (c driveClient) restore(ctx context.Context, token *oauth2.Token, id string, backend *Backend) (RestoreOutcome, error) {
	path, err := c.download(ctx, token, id, filepath.Dir(backend.dbPath))
	if err != nil {
		return RestoreOutcome{}, err
	}
	// ReplaceDatabase renames the file on success; remove it on any failure.
	outcome, err := backend.ReplaceDatabase(ctx, path)
	if err != nil {
		os.Remove(path)
		return RestoreOutcome{}, err
	}
	return outcome, nil
}
