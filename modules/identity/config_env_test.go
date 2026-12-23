package identity_test

import (
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

func TestConfigFromEnv(t *testing.T) {
	t.Setenv("IDENTITY_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("IDENTITY_ACCESS_TTL", "5m")
	t.Setenv("IDENTITY_TRUSTED_ORIGINS", "https://a.example.com,https://b.example.com")
	t.Setenv("IDENTITY_SKIP_EMAIL_VERIFICATION", "true")
	t.Setenv("IDENTITY_PASSWORD_MIN", "14")
	t.Setenv("IDENTITY_LINK_RESET_PASSWORD", "/auth/reset")
	cfg, err := nitro.ConfigOf[identity.Config]()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AccessTTL != 5*time.Minute || len(cfg.TrustedOrigins) != 2 || !cfg.SkipEmailVerification ||
		cfg.Password.MinLength != 14 || cfg.Links.ResetPassword != "/auth/reset" {
		t.Fatalf("ConfigOf: %+v", cfg)
	}
	if _, err := identity.New(cfg); err != nil {
		t.Fatal(err)
	}
}
