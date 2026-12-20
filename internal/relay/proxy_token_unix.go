//go:build linux || darwin

package relay

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// ProxyURL is for a private Codex configuration only. It includes the
// local client capability and must never appear in status or logs.
func ProxyURL(root string) (string, error) {
	token, err := proxyToken(root, false)
	if err != nil {
		return "", err
	}
	return "http://" + proxyAddress + "/" + token + "/backend-api", nil
}

func proxyToken(root string, create bool) (string, error) {
	dir, err := privateDir(root, create)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "proxy-token")
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if create && errors.Is(err, os.ErrNotExist) {
		token := rand.Text() + rand.Text()
		file, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0600)
		if err != nil {
			return "", errControl
		}
		_, err = file.WriteString(token)
		if errors.Join(err, file.Sync(), file.Close()) != nil {
			return "", errControl
		}
		return token, nil
	}
	if err != nil {
		return "", err
	}
	defer file.Close()
	var st unix.Stat_t
	if unix.Fstat(int(file.Fd()), &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG ||
		st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 || st.Mode&0077 != 0 {
		return "", errControl
	}
	raw, err := io.ReadAll(io.LimitReader(file, proxyTokenSize+1))
	if err != nil || len(raw) != proxyTokenSize || !validProxyToken(string(raw)) {
		return "", errControl
	}
	return string(raw), nil
}
