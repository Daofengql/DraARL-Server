package captcha

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"log"
	"strings"
	"sync"
	"time"

	"draarl/internal/config"

	"github.com/redis/go-redis/v9"
)

// VendorStore manages short-lived third-party captcha challenges, replay guards, and verified proofs.
type VendorStore interface {
	IssueChallenge(ctx context.Context, id, clientIP string, ttl time.Duration) error
	ConsumeChallenge(ctx context.Context, id, clientIP string) (bool, error)
	ClaimTicket(ctx context.Context, provider, ticket string, ttl time.Duration) (bool, error)
	StoreProof(ctx context.Context, id, code, clientIP string, ttl time.Duration) error
	ConsumeProof(ctx context.Context, id, code, clientIP string) (bool, error)
}

var (
	vendorStoreMu     sync.RWMutex
	activeVendorStore VendorStore = newMemoryVendorStore()
)

func currentVendorStore() VendorStore {
	vendorStoreMu.RLock()
	store := activeVendorStore
	vendorStoreMu.RUnlock()
	if store == nil {
		return newMemoryVendorStore()
	}
	return store
}

// InitVendorStore enables Redis-backed captcha state when configured and reachable,
// falling back to an in-memory store otherwise.
func InitVendorStore(cfg *config.Configuration) {
	vendorStoreMu.Lock()
	defer vendorStoreMu.Unlock()
	if cfg == nil || strings.TrimSpace(cfg.Redis.Host) == "" {
		activeVendorStore = newMemoryVendorStore()
		return
	}
	client := redis.NewClient(&redis.Options{
		Addr:                  cfg.RedisAddr(),
		Password:              cfg.Redis.Password,
		DB:                    cfg.Redis.DB,
		DialTimeout:           2 * time.Second,
		ReadTimeout:           2 * time.Second,
		WriteTimeout:          2 * time.Second,
		ContextTimeoutEnabled: true,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		log.Printf("[CAPTCHA] Redis 不可用，降级为内存状态存储: %v", err)
		activeVendorStore = newMemoryVendorStore()
		return
	}
	prefix := strings.TrimSuffix(strings.TrimSpace(cfg.Redis.Prefix), ":") + ":captcha"
	activeVendorStore = &redisVendorStore{client: client, prefix: prefix}
	log.Printf("[CAPTCHA] 已启用 Redis 验证状态存储: %s", cfg.RedisAddr())
}

// SetVendorStoreForTest replaces the active vendor store and returns a restore function.
func SetVendorStoreForTest(store VendorStore) func() {
	vendorStoreMu.Lock()
	prev := activeVendorStore
	activeVendorStore = store
	vendorStoreMu.Unlock()
	return func() {
		vendorStoreMu.Lock()
		activeVendorStore = prev
		vendorStoreMu.Unlock()
	}
}

// GenerateRandomHex returns numBytes of cryptographic randomness encoded as lowercase hex.
func GenerateRandomHex(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// IssueVendorChallenge stores an IP-bound one-time vendor challenge.
func IssueVendorChallenge(ctx context.Context, id, clientIP string, ttl time.Duration) error {
	return currentVendorStore().IssueChallenge(ctx, id, clientIP, ttl)
}

// ConsumeVendorChallenge atomically consumes an IP-bound vendor challenge.
func ConsumeVendorChallenge(ctx context.Context, id, clientIP string) (bool, error) {
	return currentVendorStore().ConsumeChallenge(ctx, id, clientIP)
}

// ClaimVendorTicket claims a vendor ticket once to guard against replay attacks.
func ClaimVendorTicket(ctx context.Context, provider, ticket string, ttl time.Duration) (bool, error) {
	return currentVendorStore().ClaimTicket(ctx, provider, ticket, ttl)
}

// StoreVendorProof stores a single-use IP-bound proof returned to the client after server verification.
func StoreVendorProof(ctx context.Context, id, code, clientIP string, ttl time.Duration) error {
	return currentVendorStore().StoreProof(ctx, id, code, clientIP, ttl)
}

// ConsumeVendorProof atomically validates and consumes a single-use IP-bound proof.
func ConsumeVendorProof(ctx context.Context, id, code, clientIP string) (bool, error) {
	return currentVendorStore().ConsumeProof(ctx, id, code, clientIP)
}

func challengeDigest(id, clientIP string) string {
	sum := sha256.Sum256([]byte("challenge|" + id + "|" + clientIP))
	return hex.EncodeToString(sum[:])
}

func proofDigest(id, code, clientIP string) string {
	sum := sha256.Sum256([]byte("proof|" + id + "|" + code + "|" + clientIP))
	return hex.EncodeToString(sum[:])
}

func ticketDigest(provider, ticket string) string {
	sum := sha256.Sum256([]byte("ticket|" + provider + "|" + ticket))
	return hex.EncodeToString(sum[:])
}

type memoryVendorEntry struct {
	digest    string
	expiresAt time.Time
}

type memoryVendorStore struct {
	mu      sync.Mutex
	entries map[string]memoryVendorEntry
}

func newMemoryVendorStore() *memoryVendorStore {
	return &memoryVendorStore{entries: make(map[string]memoryVendorEntry)}
}

func (s *memoryVendorStore) cleanupLocked(now time.Time) {
	for k, v := range s.entries {
		if now.After(v.expiresAt) {
			delete(s.entries, k)
		}
	}
}

func (s *memoryVendorStore) setEntry(key, digest string, ttl time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.cleanupLocked(now)
	s.entries[key] = memoryVendorEntry{digest: digest, expiresAt: now.Add(ttl)}
}

func (s *memoryVendorStore) consumeEntry(key, expected string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	entry, ok := s.entries[key]
	delete(s.entries, key)
	if !ok || now.After(entry.expiresAt) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(entry.digest), []byte(expected)) == 1
}

func (s *memoryVendorStore) IssueChallenge(_ context.Context, id, clientIP string, ttl time.Duration) error {
	s.setEntry("challenge:"+id, challengeDigest(id, clientIP), ttl)
	return nil
}

func (s *memoryVendorStore) ConsumeChallenge(_ context.Context, id, clientIP string) (bool, error) {
	return s.consumeEntry("challenge:"+id, challengeDigest(id, clientIP)), nil
}

func (s *memoryVendorStore) ClaimTicket(_ context.Context, provider, ticket string, ttl time.Duration) (bool, error) {
	key := "ticket:" + provider + ":" + ticketDigest(provider, ticket)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.cleanupLocked(now)
	if existing, ok := s.entries[key]; ok && !now.After(existing.expiresAt) {
		return false, nil
	}
	s.entries[key] = memoryVendorEntry{digest: "1", expiresAt: now.Add(ttl)}
	return true, nil
}

func (s *memoryVendorStore) StoreProof(_ context.Context, id, code, clientIP string, ttl time.Duration) error {
	s.setEntry("proof:"+id, proofDigest(id, code, clientIP), ttl)
	return nil
}

func (s *memoryVendorStore) ConsumeProof(_ context.Context, id, code, clientIP string) (bool, error) {
	return s.consumeEntry("proof:"+id, proofDigest(id, code, clientIP)), nil
}

// Atomic Lua GET+DEL for Redis < 6.2 compatibility (GETDEL requires Redis >= 6.2).
var captchaGetDelScript = redis.NewScript(`
local v = redis.call('GET', KEYS[1])
if v then
  redis.call('DEL', KEYS[1])
end
return v
`)

type redisVendorStore struct {
	client *redis.Client
	prefix string
}

func (s *redisVendorStore) entryKey(kind, id string) string {
	return s.prefix + ":" + kind + ":" + id
}

func (s *redisVendorStore) getDel(ctx context.Context, key, expected string) (bool, error) {
	val, err := captchaGetDelScript.Run(ctx, s.client, []string{key}).Text()
	if err == redis.Nil {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare([]byte(val), []byte(expected)) == 1, nil
}

func (s *redisVendorStore) IssueChallenge(ctx context.Context, id, clientIP string, ttl time.Duration) error {
	return s.client.Set(ctx, s.entryKey("challenge", id), challengeDigest(id, clientIP), ttl).Err()
}

func (s *redisVendorStore) ConsumeChallenge(ctx context.Context, id, clientIP string) (bool, error) {
	return s.getDel(ctx, s.entryKey("challenge", id), challengeDigest(id, clientIP))
}

func (s *redisVendorStore) ClaimTicket(ctx context.Context, provider, ticket string, ttl time.Duration) (bool, error) {
	key := s.entryKey("ticket:"+provider, ticketDigest(provider, ticket))
	return s.client.SetNX(ctx, key, "1", ttl).Result()
}

func (s *redisVendorStore) StoreProof(ctx context.Context, id, code, clientIP string, ttl time.Duration) error {
	return s.client.Set(ctx, s.entryKey("proof", id), proofDigest(id, code, clientIP), ttl).Err()
}

func (s *redisVendorStore) ConsumeProof(ctx context.Context, id, code, clientIP string) (bool, error) {
	return s.getDel(ctx, s.entryKey("proof", id), proofDigest(id, code, clientIP))
}
