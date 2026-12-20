package codex

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

const maxAPIKeyBytes = 8192

var errAPIKeyInput = errors.New("provide one API key using redirected standard input")

// LoginAPIKey delegates file creation to Codex. Only its stdin receives the
// key. The child environment, arguments and error messages must stay clean.
func (a Adapter) LoginAPIKey(ctx context.Context, home string, in io.Reader) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := readKeyInput(ctx, in)
	if err != nil {
		return err
	}
	defer clear(raw)
	key := bytes.TrimSpace(raw)
	if !validAPIKey(key) {
		return errAPIKeyInput
	}
	if err := configureFileStorage(home); err != nil {
		return err
	}
	cmd, err := isolatedCommand(ctx, home, "--no-daemon", "login", "--with-api-key")
	if err != nil {
		return err
	}
	cmd.Stdin = io.MultiReader(bytes.NewReader(key), strings.NewReader("\n"))
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("Codex API key sign-in failed")
	}
	if !a.savedAPIKey(home, key) {
		return errors.New("Codex did not save the supplied API key")
	}
	return nil
}

func validAPIKey(key []byte) bool {
	if len(key) == 0 || len(key) > maxAPIKeyBytes {
		return false
	}
	for _, b := range key {
		if b < '!' || b > '~' {
			return false
		}
	}
	return true
}

func readKeyInput(ctx context.Context, in io.Reader) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if in == nil {
		return nil, errAPIKeyInput
	}
	if file, ok := in.(*os.File); ok {
		info, err := file.Stat()
		if err != nil || (!info.Mode().IsRegular() && info.Mode()&os.ModeNamedPipe == 0) {
			return nil, errAPIKeyInput
		}
	}
	// A pipe can stay open indefinitely. Bound the wait as well as the size,
	// and discard a late result if the caller has already canceled.
	result := make(chan []byte)
	go func() {
		raw, err := io.ReadAll(io.LimitReader(in, maxAPIKeyBytes+1))
		if err != nil || len(raw) > maxAPIKeyBytes {
			clear(raw)
			raw = nil
		}
		select {
		case result <- raw:
		case <-ctx.Done():
			clear(raw)
		}
	}()
	select {
	case raw := <-result:
		if raw == nil {
			return nil, errAPIKeyInput
		}
		return raw, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (a Adapter) savedAPIKey(home string, key []byte) bool {
	path := a.CredentialPath(home)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var auth activeLogin
	if json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&auth) != nil {
		return false
	}
	return (auth.Mode == "" || auth.Mode == "apikey") &&
		subtle.ConstantTimeCompare([]byte(auth.APIKey), key) == 1
}
