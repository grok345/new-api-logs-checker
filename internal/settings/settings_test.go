package settings

import (
	"strings"
	"testing"
)

func TestVendorAccountSecrets(t *testing.T) {
	c, err := NewCipher("test")
	if err != nil {
		t.Fatal(err)
	}
	in := Default()
	in.VendorAccounts = []VendorAccount{{
		Vendor: "relay", BaseURL: "https://relay.example.com/v1/", UserID: "42", AccessToken: "at-secret",
		Keys: []VendorKey{{Name: "主 key", Key: "sk-abcdefghijklmnop"}, {Name: "", Key: ""}},
	}}
	if err := in.Validate(); err != nil {
		t.Fatal(err)
	}
	a := in.VendorAccounts[0]
	if a.ID == "" || a.BaseURL != "https://relay.example.com/v1" || a.BalanceType != BalanceNewAPI || a.QuotaPerUnit != 500000 || len(a.Keys) != 1 || a.Keys[0].ID == "" {
		t.Fatalf("validate: %+v", a)
	}
	if err := c.ApplySecrets(in, Default()); err != nil {
		t.Fatal(err)
	}
	stored := in
	sa := stored.VendorAccounts[0]
	if !strings.HasPrefix(sa.AccessToken, encPrefix) || !strings.HasPrefix(sa.Keys[0].Key, encPrefix) || sa.Keys[0].Hint != "sk-ab…mnop" {
		t.Fatalf("not encrypted: %+v", sa)
	}

	// the browser only ever sees masks
	m := stored.Masked()
	if m.VendorAccounts[0].AccessToken != Mask || m.VendorAccounts[0].Keys[0].Key != Mask || m.VendorAccounts[0].Keys[0].Hint != "sk-ab…mnop" {
		t.Fatalf("masked: %+v", m.VendorAccounts[0])
	}
	// saving the masked copy keeps the secrets; a new key is encrypted
	back := m.Clone()
	back.VendorAccounts[0].Keys = append(back.VendorAccounts[0].Keys, VendorKey{Name: "new", Key: "sk-new-key-123456"})
	if err := back.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := c.ApplySecrets(back, stored); err != nil {
		t.Fatal(err)
	}
	ba := back.VendorAccounts[0]
	if ba.AccessToken != sa.AccessToken || ba.Keys[0].Key != sa.Keys[0].Key || ba.Keys[0].Hint != "sk-ab…mnop" {
		t.Fatal("masked secrets not kept")
	}
	if plain, _ := c.Decrypt(ba.Keys[1].Key); plain != "sk-new-key-123456" || ba.Keys[1].ID == ba.Keys[0].ID {
		t.Fatalf("new key: %q %+v", plain, ba.Keys)
	}
	// a mask that matches nothing is an error, never an empty secret
	bad := m.Clone()
	bad.VendorAccounts[0].Keys[0].ID = "other"
	if err := c.ApplySecrets(bad, stored); err == nil {
		t.Fatal("expected error for unknown masked key")
	}
}

func TestVendorAccountValidation(t *testing.T) {
	cases := map[string]VendorAccount{
		"没有填写供应商":       {BaseURL: "https://x"},
		"Base URL 无效":   {Vendor: "v", BaseURL: "ftp://x"},
		"需要填写 Base URL": {Vendor: "v", BalanceType: BalanceNewAPI},
		"还需要填写用户 ID":    {Vendor: "v", BaseURL: "https://x", AccessToken: "t"},
		"余额接口类型无效":      {Vendor: "v", BalanceType: "x"},
	}
	for want, a := range cases {
		s := Default()
		s.VendorAccounts = []VendorAccount{a}
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", want, err)
		}
	}
	s := Default()
	s.VendorAccounts = []VendorAccount{{Vendor: "ds", BalanceType: BalanceDeepSeek}}
	if err := s.Validate(); err != nil {
		t.Fatal(err) // providers with a default endpoint need no Base URL
	}
}

func TestKeyHint(t *testing.T) {
	for in, want := range map[string]string{"sk-abcdefghijklmnop": "sk-ab…mnop", "short-key1": "…key1", "abc": "…"} {
		if got := KeyHint(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}
