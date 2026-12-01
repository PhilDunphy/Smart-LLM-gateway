package config

import "testing"

func TestSkipsProvidersWithoutKeys(t *testing.T) {
	t.Setenv("HAS_KEY", "x")
	c := &Config{
		Tenants: []Tenant{{Name: "a"}},
		Providers: []Provider{
			{Name: "keyed", Tier: "large", APIKeyEnv: "HAS_KEY"},
			{Name: "missing", Tier: "small", APIKeyEnv: "NOPE_NOT_SET"},
			{Name: "local", Tier: "small"},
		},
	}
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}
	if len(c.Providers) != 2 || len(c.Skipped) != 1 || c.Providers[0].TimeoutMS == 0 {
		t.Fatalf("providers=%+v skipped=%v", c.Providers, c.Skipped)
	}
}

func TestNoUsableProviders(t *testing.T) {
	c := &Config{Tenants: []Tenant{{Name: "a"}}, Providers: []Provider{{Name: "m", Tier: "small", APIKeyEnv: "NOPE_NOT_SET"}}}
	if c.validate() == nil {
		t.Fatal("expected error")
	}
}

func TestPortEnv(t *testing.T) {
	t.Setenv("PORT", "10000")
	if listenAddr() != ":10000" {
		t.Fatal(listenAddr())
	}
}
