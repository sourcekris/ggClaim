//go:build windows

package storage

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/sourcekris/ggClaim/internal/store"
)

var (
	modCrypt32             = windows.NewLazySystemDLL("crypt32.dll")
	procCryptProtectData   = modCrypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = modCrypt32.NewProc("CryptUnprotectData")
	dpapiEntropy           = []byte("ggClaim-dpapi-vault-v1")
)

type dataBlob struct {
	cbData uint32
	pbData *byte
}

func makeBlob(b []byte) *dataBlob {
	if len(b) == 0 {
		return &dataBlob{}
	}
	return &dataBlob{
		cbData: uint32(len(b)),
		pbData: &b[0],
	}
}

func dpapiEncrypt(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, nil
	}
	in := makeBlob(plain)
	ent := makeBlob(dpapiEntropy)
	var out dataBlob

	const cryptProtectUIForbidden = 0x1
	r1, _, err := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(in)),
		0,
		uintptr(unsafe.Pointer(ent)),
		0,
		0,
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&out)),
	)
	if r1 == 0 {
		return nil, fmt.Errorf("CryptProtectData: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.pbData)))

	buf := unsafe.Slice(out.pbData, out.cbData)
	res := make([]byte, len(buf))
	copy(res, buf)
	return res, nil
}

func dpapiDecrypt(cipher []byte) ([]byte, error) {
	if len(cipher) == 0 {
		return nil, nil
	}
	in := makeBlob(cipher)
	ent := makeBlob(dpapiEntropy)
	var out dataBlob

	const cryptProtectUIForbidden = 0x1
	r1, _, err := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(in)),
		0,
		uintptr(unsafe.Pointer(ent)),
		0,
		0,
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&out)),
	)
	if r1 == 0 {
		return nil, fmt.Errorf("CryptUnprotectData: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.pbData)))

	buf := unsafe.Slice(out.pbData, out.cbData)
	res := make([]byte, len(buf))
	copy(res, buf)
	return res, nil
}

// SaveCredentials merges non-empty fields with any existing credentials for id,
// encrypts the payload with Windows DPAPI (current user scope), and persists vault.json.
func (m *Manager) SaveCredentials(id store.StoreID, update store.Credentials) (store.Credentials, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	cur, _ := m.loadCredentialsLocked(id)
	if update.Email != "" {
		cur.Email = update.Email
	}
	if update.Password != "" {
		cur.Password = update.Password
	}
	if update.OTPSecret != "" {
		cur.OTPSecret = update.OTPSecret
	}
	if update.ParentalPIN != "" {
		cur.ParentalPIN = update.ParentalPIN
	}

	raw, err := json.Marshal(cur)
	if err != nil {
		return store.Credentials{}, err
	}
	enc, err := dpapiEncrypt(raw)
	if err != nil {
		return store.Credentials{}, err
	}
	m.vault[id] = base64.StdEncoding.EncodeToString(enc)
	if err := writeJSONAtomic(filepath.Join(m.rootDir, "vault.json"), m.vault); err != nil {
		return store.Credentials{}, err
	}
	return cur, nil
}

// LoadCredentials decrypts saved DPAPI credentials for id into memory.
func (m *Manager) LoadCredentials(id store.StoreID) (store.Credentials, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadCredentialsLocked(id)
}

func (m *Manager) loadCredentialsLocked(id store.StoreID) (store.Credentials, error) {
	b64, ok := m.vault[id]
	if !ok || b64 == "" {
		return store.Credentials{}, nil
	}
	enc, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return store.Credentials{}, fmt.Errorf("decode vault entry: %w", err)
	}
	plain, err := dpapiDecrypt(enc)
	if err != nil {
		return store.Credentials{}, err
	}
	var creds store.Credentials
	if err := json.Unmarshal(plain, &creds); err != nil {
		return store.Credentials{}, fmt.Errorf("parse decrypted credentials: %w", err)
	}
	return creds, nil
}

// ClearCredentials deletes stored credentials for id from vault.json.
func (m *Manager) ClearCredentials(id store.StoreID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.vault, id)
	return writeJSONAtomic(filepath.Join(m.rootDir, "vault.json"), m.vault)
}
