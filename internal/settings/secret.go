package settings

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// Mask is returned to the browser instead of a stored secret.
const Mask = "********"

const encPrefix = "enc:v1:"

// Cipher encrypts secrets (SMTP password, Telegram token) at rest.
type Cipher struct{ aead cipher.AEAD }

// NewCipher derives an AES-256-GCM key from secretKey.
func NewCipher(secretKey string) (*Cipher, error) {
	if secretKey == "" {
		return nil, errors.New("empty secret key")
	}
	// "new-api-checker" is the project's former name. It is part of the key
	// derivation: changing it makes every stored secret undecryptable.
	k := sha256.Sum256([]byte("new-api-checker:" + secretKey))
	block, err := aes.NewCipher(k[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Cipher{aead: aead}, nil
}

// Encrypt returns an "enc:v1:" string. Empty input stays empty.
func (c *Cipher) Encrypt(plain string) (string, error) {
	if plain == "" || strings.HasPrefix(plain, encPrefix) {
		return plain, nil
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := c.aead.Seal(nonce, nonce, []byte(plain), nil)
	return encPrefix + base64.RawStdEncoding.EncodeToString(out), nil
}

// Decrypt reverses Encrypt. Plain (legacy) values are returned unchanged.
func (c *Cipher) Decrypt(v string) (string, error) {
	if !strings.HasPrefix(v, encPrefix) {
		return v, nil
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(v, encPrefix))
	if err != nil {
		return "", err
	}
	ns := c.aead.NonceSize()
	if len(raw) < ns {
		return "", errors.New("ciphertext too short")
	}
	plain, err := c.aead.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", errors.New("无法解密已保存的密钥（SECRET_KEY 是否变更过？）")
	}
	return string(plain), nil
}

// Masked returns a copy of s with secrets replaced by Mask (if set).
func (s *Settings) Masked() *Settings {
	c := s.Clone()
	if c.SMTP.Password != "" {
		c.SMTP.Password = Mask
	}
	if c.Telegram.BotToken != "" {
		c.Telegram.BotToken = Mask
	}
	for i := range c.VendorAccounts {
		a := &c.VendorAccounts[i]
		if a.AccessToken != "" {
			a.AccessToken = Mask
		}
		for j := range a.Keys {
			if a.Keys[j].Key != "" {
				a.Keys[j].Key = Mask
			}
		}
	}
	return c
}

// KeyHint shows enough of an API key to recognise it: "sk-ab…wxyz".
func KeyHint(k string) string {
	r := []rune(k)
	if len(r) <= 10 {
		if len(r) <= 4 {
			return "…"
		}
		return "…" + string(r[len(r)-4:])
	}
	return string(r[:5]) + "…" + string(r[len(r)-4:])
}

// ApplySecrets prepares incoming settings for storage: masked values keep the
// previously stored secret, new values are encrypted.
func (c *Cipher) ApplySecrets(incoming, stored *Settings) error {
	var err error
	if incoming.SMTP.Password == Mask {
		incoming.SMTP.Password = stored.SMTP.Password
	} else if incoming.SMTP.Password, err = c.Encrypt(incoming.SMTP.Password); err != nil {
		return err
	}
	if incoming.Telegram.BotToken == Mask {
		incoming.Telegram.BotToken = stored.Telegram.BotToken
	} else if incoming.Telegram.BotToken, err = c.Encrypt(strings.TrimSpace(incoming.Telegram.BotToken)); err != nil {
		return err
	}
	// vendor accounts: matched by account id and key id
	old := map[string]*VendorAccount{}
	for i := range stored.VendorAccounts {
		old[stored.VendorAccounts[i].ID] = &stored.VendorAccounts[i]
	}
	for i := range incoming.VendorAccounts {
		a := &incoming.VendorAccounts[i]
		prev := old[a.ID]
		if a.AccessToken == Mask {
			if prev == nil {
				return fmt.Errorf("供应商 %q 的访问令牌丢失，请重新填写", a.Vendor)
			}
			a.AccessToken = prev.AccessToken
		} else if a.AccessToken, err = c.Encrypt(a.AccessToken); err != nil {
			return err
		}
		for j := range a.Keys {
			k := &a.Keys[j]
			if k.Key == Mask {
				var found *VendorKey
				if prev != nil {
					for x := range prev.Keys {
						if prev.Keys[x].ID == k.ID {
							found = &prev.Keys[x]
						}
					}
				}
				if found == nil {
					return fmt.Errorf("供应商 %q 的 Key「%s」丢失，请重新填写", a.Vendor, k.Name)
				}
				k.Key, k.Hint = found.Key, found.Hint
				continue
			}
			if strings.HasPrefix(k.Key, encPrefix) { // not from the UI (seed / import)
				continue
			}
			k.Hint = KeyHint(k.Key)
			if k.Key, err = c.Encrypt(k.Key); err != nil {
				return err
			}
		}
	}
	return nil
}
