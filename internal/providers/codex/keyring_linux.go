package codex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"zss.local/zai/internal/manager/provider"
)

const (
	keyringService     = "Codex Auth"
	keyringApplication = "rust-keyring"
	// libsecret secret-tool reads at most 8192 bytes from standard input.
	maxKeyringWrite = 8191
	maxKeyringRead  = 1 << 20
)

var errKeyringUnavailable = errors.New("cannot access Codex's Linux Secret Service entry")
var errKeyringConflict = errors.New("the Codex keyring entry changed or could not be uniquely verified")

type linuxCredentialStore struct {
	home, account, secretTool, dbusTool, bus string
}

func openKeyring(home string, config map[string]any) (provider.CredentialStore, error) {
	if err := directKeyringConfig(config); err != nil {
		return nil, err
	}
	if err := activationHome(home); err != nil {
		return nil, err
	}
	physical, err := filepath.EvalSymlinks(home)
	if err != nil || physical != home || !utf8.ValidString(home) {
		return nil, errors.New("expected the canonical path of the Codex keyring home")
	}
	secretTool, secretErr := exec.LookPath("secret-tool")
	dbusTool, dbusErr := exec.LookPath("gdbus")
	bus := strings.TrimSpace(os.Getenv("DBUS_SESSION_BUS_ADDRESS"))
	if secretErr != nil || dbusErr != nil || bus == "" {
		return nil, errors.New("Codex keyring storage requires secret-tool, gdbus and a D-Bus session")
	}
	// Codex namespaces each native direct keyring entry by the canonical
	// path of its home. The account label does not contain credential data.
	hash := sha256.Sum256([]byte(home))
	return &linuxCredentialStore{
		home: home, account: "cli|" + hex.EncodeToString(hash[:8]), secretTool: secretTool,
		dbusTool: dbusTool, bus: bus,
	}, nil
}

func directKeyringConfig(config map[string]any) error {
	selected, _ := selectedConfig(config)
	for _, section := range []map[string]any{config, selected} {
		features, _ := section["features"].(map[string]any)
		if value, set := features["secret_auth_storage"]; set && value != false {
			return errors.New("Codex encrypted secrets storage is unsupported, use the native direct keyring or file storage")
		}
	}
	return nil
}

func (s *linuxCredentialStore) verifyConfig() error {
	config, err := readStorageConfig(s.home)
	if err != nil {
		return err
	}
	mode, err := configuredStorage(config)
	if err != nil || mode != "keyring" || activationHome(s.home) != nil {
		return errKeyringConflict
	}
	return directKeyringConfig(config)
}

func (s *linuxCredentialStore) Read() ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	item, err := s.findItem(ctx)
	if err != nil {
		return nil, err
	}
	return s.readItem(ctx, item)
}

func (s *linuxCredentialStore) readItem(ctx context.Context, item keyringItem) ([]byte, error) {
	if item.path == "" {
		return nil, fs.ErrNotExist
	}
	raw, err := s.run(ctx, s.secretTool, nil, append([]string{"lookup"}, s.attributes()...)...)
	if err != nil || len(raw) == 0 {
		return nil, errKeyringUnavailable
	}
	if next, err := s.findItem(ctx); err != nil || next != item {
		return nil, errKeyringConflict
	}
	return raw, nil
}

func (s *linuxCredentialStore) Replace(previous, replacement []byte) error {
	if len(replacement) > maxKeyringWrite || len(previous) > maxKeyringWrite {
		return errors.New("Codex keyring update exceeds secret-tool's input size limit")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	item, err := s.findItem(ctx)
	if err != nil {
		return err
	}
	current, err := s.readItem(ctx, item)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if !bytes.Equal(current, previous) {
		return errKeyringConflict
	}
	if bytes.Equal(current, replacement) {
		return nil
	}
	if replacement == nil {
		_, err = s.run(ctx, s.secretTool, nil, append([]string{"clear"}, s.attributes()...)...)
	} else {
		options := []string{"store", "--collection=" + item.collection, "--label=Codex Auth"}
		_, err = s.run(ctx, s.secretTool, replacement, append(options, s.attributes()...)...)
	}
	if err != nil {
		return errKeyringUnavailable
	}
	next, err := s.findItem(ctx)
	if err != nil {
		return errKeyringConflict
	}
	verified, err := s.readItem(ctx, next)
	if err != nil && !errors.Is(err, fs.ErrNotExist) || !bytes.Equal(verified, replacement) {
		return errKeyringConflict
	}
	return nil
}

func (s *linuxCredentialStore) attributes() []string {
	return []string{"service", keyringService, "username", s.account, "target", "default", "application", keyringApplication}
}

// Keep the secret in a bounded pipe, never an argument, environment value
// or diagnostic. Both subprocesses use the caller's selected session bus.
func (s *linuxCredentialStore) run(ctx context.Context, tool string, input []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Env = append(os.Environ(), "DBUS_SESSION_BUS_ADDRESS="+s.bus)
	cmd.Stdin = bytes.NewReader(input)
	var reply keyringOutput
	cmd.Stdout = &reply
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return nil, errKeyringUnavailable
	}
	return reply.data.Bytes(), nil
}

type keyringOutput struct{ data bytes.Buffer }

func (o *keyringOutput) Write(p []byte) (int, error) {
	if len(p) > maxKeyringRead-o.data.Len() {
		return 0, errKeyringUnavailable
	}
	return o.data.Write(p)
}
