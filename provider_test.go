package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func mpResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    &http.Request{},
	}
}

func TestMercadoPagoCreatePix(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost || r.URL.String() != "https://api.mercadopago.com/v1/payments" {
			t.Fatalf("requisição inesperada: %s %s", r.Method, r.URL)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer token-backend" {
			t.Fatalf("Authorization inesperado: %q", got)
		}
		if got := r.Header.Get("X-Idempotency-Key"); got != "ref-unica-123" {
			t.Fatalf("chave de idempotência inesperada: %q", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["payment_method_id"] != "pix" || body["transaction_amount"] != float64(15) {
			t.Fatalf("cobrança não corresponde ao Pix de R$ 15,00: %#v", body)
		}
		if body["external_reference"] != "ref-unica-123" {
			t.Fatalf("referência externa inesperada: %#v", body["external_reference"])
		}
		return mpResponse(http.StatusCreated, `{"id":123456,"status":"pending","point_of_interaction":{"transaction_data":{"qr_code":"000201PIX-COPIA-COLA","qr_code_base64":"aW1hZ2Vwbmc="}}}`), nil
	})}
	mp := &MercadoPago{c: client}
	got, err := mp.Create(context.Background(), "token-backend", 1500, "ref-unica-123", "cliente@example.com", "Cliente Teste", "Acesso internet")
	if err != nil {
		t.Fatal(err)
	}
	if got.ProviderID != "123456" || got.QRCode != "000201PIX-COPIA-COLA" || got.QRImage != "aW1hZ2Vwbmc=" {
		t.Fatalf("resposta Pix incompleta: %#v", got)
	}
}

func TestMercadoPagoStatusReturnsPaymentData(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.String() != "https://api.mercadopago.com/v1/payments/123456" {
			t.Fatalf("consulta inesperada: %s %s", r.Method, r.URL)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer token-backend" {
			t.Fatalf("Authorization inesperado: %q", got)
		}
		return mpResponse(http.StatusOK, `{"status":"approved","transaction_amount":15.00,"currency_id":"BRL","external_reference":"ref-unica-123"}`), nil
	})}
	mp := &MercadoPago{c: client}
	got, err := mp.Status(context.Background(), "token-backend", "123456")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != "approved" || got.Cents != 1500 || got.Currency != "BRL" || got.Ref != "ref-unica-123" {
		t.Fatalf("status retornado não confere: %#v", got)
	}
}

func TestMercadoPagoErrorsDoNotExposeResponseBody(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return mpResponse(http.StatusUnauthorized, `{"message":"segredo-interno-nao-deve-vazar"}`), nil
	})}
	mp := &MercadoPago{c: client}
	_, err := mp.Test(context.Background(), "token-backend")
	if err == nil {
		t.Fatal("esperava erro de autenticação")
	}
	if strings.Contains(err.Error(), "segredo-interno-nao-deve-vazar") || strings.Contains(err.Error(), "token-backend") {
		t.Fatalf("erro expôs conteúdo sensível: %v", err)
	}
	if !strings.Contains(err.Error(), "401") {
		t.Fatalf("erro deveria preservar o código HTTP: %v", err)
	}
}
