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
	// Keyless providers stay (for bring-your-own-key callers) but are marked.
	if len(c.Providers) != 3 || len(c.Skipped) != 1 || c.Providers[0].TimeoutMS == 0 {
		t.Fatalf("providers=%+v skipped=%v", c.Providers, c.Skipped)
	}
	if c.Providers[0].NoServerKey || !c.Providers[1].NoServerKey || c.Providers[2].NoServerKey {
		t.Fatalf("NoServerKey flags wrong: %+v", c.Providers)
	}
	if c.Providers[1].KeyName() != "nope_not_set" || c.Providers[2].KeyName() != "" {
		t.Fatal("key names")
	}
}

func TestNoProviders(t *testing.T) {
	c := &Config{Tenants: []Tenant{{Name: "a"}}}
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
