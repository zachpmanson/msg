package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// apiResponse is ejabberd's mod_http_api response shape for register/unregister.
type apiResponse struct {
	Status  string `json:"status"`
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// registerAccount calls ejabberd's HTTP Admin API to provision a new XMPP
// account, scoped (per api_permissions on the server) to the register
// command only.
func registerAccount(ctx context.Context, api *APIConfig, user, password string) error {
	body, err := json.Marshal(map[string]string{
		"user":     user,
		"host":     api.Host,
		"password": password,
	})
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(api.URL, "/")+"/register", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(api.User, api.Password)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("calling register API: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("register API returned %s: %s", resp.Status, string(respBody))
	}

	var parsed apiResponse
	if err := json.Unmarshal(respBody, &parsed); err == nil && parsed.Status == "error" {
		return fmt.Errorf("register API error (code %d): %s", parsed.Code, parsed.Message)
	}
	return nil
}

// randomPassword generates a URL-safe random password for a newly
// provisioned account.
func randomPassword() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func cmdRegister(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: msg register <name> [password]")
	}
	name := args[0]
	if strings.ContainsAny(name, "/.@ ") {
		return fmt.Errorf("register %q: account name must not contain '/', '.', '@', or spaces", name)
	}

	file, err := loadFileConfig()
	if err != nil {
		return err
	}
	if file != nil {
		if _, exists := file.Accounts[name]; exists {
			return fmt.Errorf("account %q already exists in %s; not overwriting", name, configPath())
		}
		if _, exists := file.AccountAliases[name]; exists {
			return fmt.Errorf("account %q is an alias in %s; not overwriting", name, configPath())
		}
	}

	api, err := loadAPIConfig()
	if err != nil {
		return err
	}

	password := ""
	if len(args) > 1 {
		password = args[1]
	} else {
		password, err = randomPassword()
		if err != nil {
			return fmt.Errorf("generating password: %w", err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if file != nil {
		path := configPath()
		staged, err := stageJSONAccount(name, AccountConfig{JID: name + "@" + api.Host, Password: password})
		if err != nil {
			return fmt.Errorf("preparing registration config before provisioning: %w", err)
		}
		// Never remove the sole credential artifact after an attempted request:
		// even an HTTP/transport error can have an ambiguous remote outcome.
		if err := registerAccount(ctx, api, name, password); err != nil {
			// Do not include server errors: a response might echo the password.
			return fmt.Errorf("registration failed or outcome uncertain; recovery config retained at %s (contains credentials; verify remote account before retrying)", staged)
		}
		if err := os.Rename(staged, path); err != nil {
			return fmt.Errorf("registered %s@%s but failed to update %s; recovery config retained at %s (contains credentials)", name, api.Host, path, staged)
		}
		fmt.Printf("registered %s@%s, updated %s (fill in owner before use)\n", name, api.Host, path)
		return nil
	}
	envPath := filepath.Join(dataDir(), ".env."+name)
	if _, err := os.Lstat(envPath); !os.IsNotExist(err) {
		return fmt.Errorf("%s already exists or cannot be checked; not registering %s@%s", envPath, name, api.Host)
	}
	staged, err := stageEnvAccount(name+"@"+api.Host, password)
	if err != nil {
		return fmt.Errorf("preparing registration config before provisioning: %w", err)
	}
	if err := registerAccount(ctx, api, name, password); err != nil {
		// Do not include server errors: a response might echo the password.
		return fmt.Errorf("registration failed or outcome uncertain; recovery config retained at %s (contains credentials; verify remote account before retrying)", staged)
	}
	if err := commitNoClobber(staged, envPath); err != nil {
		return fmt.Errorf("registered %s@%s but failed to write %s; recovery config retained at %s (contains credentials)", name, api.Host, envPath, staged)
	}
	fmt.Printf("registered %s@%s, wrote %s (fill in XMPP_TO before use)\n", name, api.Host, envPath)
	return nil
}

// stageEnvAccount writes a private legacy dotenv candidate before any remote
// side effect. The caller owns the staged file: retain it after uncertain
// provisioning or commit failures so the credentials remain recoverable.
func stageEnvAccount(jid, password string) (staged string, err error) {
	f, err := os.CreateTemp(dataDir(), ".msg-env-*")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			os.Remove(f.Name())
		}
	}()
	if _, err = fmt.Fprintf(f, "XMPP_JID=%s\nXMPP_PASSWORD=%s\nXMPP_TO=\n", jid, password); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	return f.Name(), nil
}

// commitNoClobber atomically publishes staged at path, failing rather than
// replacing a file that appeared after the preflight check.
func commitNoClobber(staged, path string) error {
	if err := os.Link(staged, path); err != nil {
		if _, statErr := os.Lstat(path); !os.IsNotExist(statErr) {
			return err
		}
		// Filesystems without hard links fall back to a plain rename.
		return os.Rename(staged, path)
	}
	os.Remove(staged)
	return nil
}
