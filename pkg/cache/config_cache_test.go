package cache

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	gormdb "draarl/internal/gormdb"
)

func newTestConfigCache(t *testing.T) *ConfigCache {
	t.Helper()
	cache, err := NewTwoLevelCache(CacheConfig{LocalTTL: time.Minute, MaxSize: 64})
	if err != nil {
		t.Fatal(err)
	}
	return &ConfigCache{cache: cache}
}

func TestConfigCachePreservesCaptchaRevisionAcrossJSONCache(t *testing.T) {
	cc := newTestConfigCache(t)
	var calls atomic.Int32
	cc.loadCaptcha = func(context.Context) (*gormdb.CaptchaConfig, error) {
		calls.Add(1)
		return &gormdb.CaptchaConfig{
			Provider:          gormdb.CaptchaProviderGeetest,
			GeetestCaptchaID:  "751825d7173fcabb57e56422c33266ba",
			GeetestCaptchaKey: "should-never-be-cached",
			Revision:          3,
		}, nil
	}

	ctx := context.Background()
	first, err := cc.GetPublicCaptchaConfig(ctx)
	if err != nil {
		t.Fatalf("first load failed: %v", err)
	}
	if first.Revision != 3 || first.Provider != gormdb.CaptchaProviderGeetest {
		t.Fatalf("first = %+v, want geetest rev 3", first)
	}

	second, err := cc.GetPublicCaptchaConfig(ctx)
	if err != nil {
		t.Fatalf("second load failed: %v", err)
	}
	if second.Revision != 3 || second.GeetestCaptchaID != "751825d7173fcabb57e56422c33266ba" {
		t.Fatalf("second = %+v, want cached geetest rev 3", second)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("loader calls = %d, want 1", got)
	}
}

func TestConfigCacheRefreshesLegacyZeroRevisionEntry(t *testing.T) {
	cc := newTestConfigCache(t)
	ctx := context.Background()
	// Simulate legacy cached PublicCaptchaConfig whose Revision field had json:"-".
	if err := cc.cache.Set(ctx, captchaConfigKey(), &gormdb.PublicCaptchaConfig{
		Provider:         gormdb.CaptchaProviderGeetest,
		GeetestCaptchaID: "751825d7173fcabb57e56422c33266ba",
		Revision:         4,
	}, 0); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	cc.loadCaptcha = func(context.Context) (*gormdb.CaptchaConfig, error) {
		calls.Add(1)
		return &gormdb.CaptchaConfig{
			Provider:         gormdb.CaptchaProviderGeetest,
			GeetestCaptchaID: "751825d7173fcabb57e56422c33266ba",
			Revision:         4,
		}, nil
	}

	got, err := cc.GetPublicCaptchaConfig(ctx)
	if err != nil {
		t.Fatalf("load failed: %v", err)
	}
	if got.Revision != 4 {
		t.Fatalf("Revision = %d, want 4", got.Revision)
	}
	if calls.Load() != 1 {
		t.Fatalf("loader calls = %d, want 1", calls.Load())
	}

	again, err := cc.GetPublicCaptchaConfig(ctx)
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	if again.Revision != 4 || calls.Load() != 1 {
		t.Fatalf("after refresh got rev=%d calls=%d, want rev=4 calls=1", again.Revision, calls.Load())
	}
}
