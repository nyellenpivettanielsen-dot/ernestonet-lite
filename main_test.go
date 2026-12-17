package main

import (
	"encoding/hex"
	"testing"
)

func TestPBKDF2Vector(t *testing.T) {
	// vetor gerado com a implementação de referência (hashlib.pbkdf2_hmac)
	got := hex.EncodeToString(pbkdf2([]byte("senha123"), []byte("0123456789abcdef"), 1000, 32))
	want := "9f3d9b7f1733a8c85fa5d8ce3b390d6061fb0909a8651054687461a626954374"
	if got != want {
		t.Fatalf("pbkdf2 = %s, esperado %s", got, want)
	}
}

func TestPassword(t *testing.T) {
	h := hashPass("minha-senha-forte")
	if !checkPass("minha-senha-forte", h) {
		t.Fatal("senha correta rejeitada")
	}
	if checkPass("outra-senha", h) {
		t.Fatal("senha errada aceita")
	}
	if checkPass("x", "lixo") {
		t.Fatal("hash inválido aceito")
	}
}

func TestCrypto(t *testing.T) {
	key := make([]byte, 32)
	enc, err := encrypt(key, "APP_USR-token-secreto")
	if err != nil {
		t.Fatal(err)
	}
	dec, err := decrypt(key, enc)
	if err != nil || dec != "APP_USR-token-secreto" {
		t.Fatalf("ida e volta falhou: %q %v", dec, err)
	}
	other := make([]byte, 32)
	other[0] = 1
	if _, err := decrypt(other, enc); err == nil {
		t.Fatal("chave errada deveria falhar")
	}
}

func TestNormMAC(t *testing.T) {
	if normMAC("aa:bb:cc:00:11:22") != "AA:BB:CC:00:11:22" {
		t.Fatal("normalização falhou")
	}
	for _, bad := range []string{"", "aa-bb-cc-00-11-22", "AA:BB:CC:00:11", "ZZ:BB:CC:00:11:22"} {
		if normMAC(bad) != "" {
			t.Fatalf("%q deveria ser inválido", bad)
		}
	}
}
