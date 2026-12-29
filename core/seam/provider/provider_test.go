package provider

import (
	"encoding/json"
	"testing"
)

func TestValidateProviderTypeAndSecrets(t *testing.T) {
	if err := ValidateProviderType("x.web"); err != nil {
		t.Fatalf("expected x.web valid, got %v", err)
	}
	if err := ValidateProviderType("Bad.Name"); err == nil {
		t.Fatal("expected uppercase provider type rejected")
	}
	schema := json.RawMessage(`{"type":"object","properties":{"cookie":{"type":"string","secret":true},"region":{"type":"string"}}}`)
	secrets := SecretFieldNames(schema)
	if !IsSecretField(secrets, "cookie") || !IsSecretField(secrets, "access_token") || IsSecretField(secrets, "region") {
		t.Fatalf("unexpected secret classification: %+v", secrets)
	}
}
