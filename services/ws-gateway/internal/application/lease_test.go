package application

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/contract"
)

// ---- 轻量进程内 RESP 测试服务器（仅覆盖本切片测试用到的命令 + 两个租约脚本语义） ----

type w3cRedisEntry struct {
	value string
}

type w3cRedisServer struct {
	ln net.Listener

	mu      sync.Mutex
	kv      map[string]*w3cRedisEntry
	sets    map[string]map[string]struct{}
	keyExp  map[string]time.Time
	scripts []string
	conns   map[net.Conn]struct{}
}

func newW3CRedis(t *testing.T) *w3cRedisServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake redis: %v", err)
	}
	s := &w3cRedisServer{
		ln:     ln,
		kv:     make(map[string]*w3cRedisEntry),
		sets:   make(map[string]map[string]struct{}),
		keyExp: make(map[string]time.Time),
		conns:  make(map[net.Conn]struct{}),
	}
	go s.acceptLoop()
	t.Cleanup(s.Close)
	return s
}

func (s *w3cRedisServer) Close() {
	_ = s.ln.Close()
	s.mu.Lock()
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (s *w3cRedisServer) client(t *testing.T) *redis.Client {
	t.Helper()
	rdb := redis.NewClient(&redis.Options{
		Addr:            s.ln.Addr().String(),
		Protocol:        2,
		DisableIdentity: true,
		// 兼容 go-redis 旧字段名（避免发 CLIENT SETINFO 握手命令）。
		DisableIndentity: true,
		MaxRetries:       -1,
		DialTimeout:      time.Second,
		ReadTimeout:      time.Second,
		WriteTimeout:     time.Second,
	})
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb
}

func (s *w3cRedisServer) acceptLoop() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns[c] = struct{}{}
		s.mu.Unlock()
		go s.handleConn(c)
	}
}

func (s *w3cRedisServer) handleConn(c net.Conn) {
	defer func() {
		_ = c.Close()
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
	}()
	r := bufio.NewReaderSize(c, 1<<20)
	w := bufio.NewWriterSize(c, 1<<20)
	for {
		args, err := readW3CCommand(r)
		if err != nil {
			return
		}
		reply := s.handleCommand(args)
		if _, err := w.Write(reply); err != nil {
			return
		}
		if r.Buffered() == 0 {
			if err := w.Flush(); err != nil {
				return
			}
		}
	}
}

func readW3CCommand(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimRight(line, "\r\n")
	if len(line) == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	if line[0] != '*' {
		// 兼容内联命令。
		return strings.Fields(line), nil
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil || n < 0 {
		return nil, fmt.Errorf("bad resp array header %q", line)
	}
	args := make([]string, 0, n)
	for i := 0; i < n; i++ {
		hdr, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		hdr = strings.TrimRight(hdr, "\r\n")
		if len(hdr) == 0 || hdr[0] != '$' {
			return nil, fmt.Errorf("bad resp bulk header %q", hdr)
		}
		size, err := strconv.Atoi(hdr[1:])
		if err != nil || size < 0 {
			return nil, fmt.Errorf("bad resp bulk length %q", hdr)
		}
		buf := make([]byte, size+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		args = append(args, string(buf[:size]))
	}
	return args, nil
}

func w3cBulk(s string) []byte {
	return []byte("$" + strconv.Itoa(len(s)) + "\r\n" + s + "\r\n")
}

func w3cArray(vals []string) []byte {
	var b strings.Builder
	b.WriteString("*" + strconv.Itoa(len(vals)) + "\r\n")
	for _, v := range vals {
		b.Write(w3cBulk(v))
	}
	return []byte(b.String())
}

func w3cInt(n int64) []byte {
	return []byte(":" + strconv.FormatInt(n, 10) + "\r\n")
}

func (s *w3cRedisServer) cleanExpiredLocked(key string) {
	if deadline, ok := s.keyExp[key]; ok && !time.Now().Before(deadline) {
		delete(s.keyExp, key)
		delete(s.kv, key)
		delete(s.sets, key)
	}
}

func (s *w3cRedisServer) existsLocked(key string) bool {
	s.cleanExpiredLocked(key)
	if _, ok := s.kv[key]; ok {
		return true
	}
	_, ok := s.sets[key]
	return ok
}

func (s *w3cRedisServer) handleCommand(args []string) []byte {
	if len(args) == 0 {
		return []byte("-ERR empty command\r\n")
	}
	cmd := strings.ToUpper(args[0])
	s.mu.Lock()
	defer s.mu.Unlock()
	switch cmd {
	case "HELLO":
		return w3cArray([]string{"server", "fake", "proto", "2"})
	case "PING":
		return []byte("+PONG\r\n")
	case "SET":
		if len(args) < 3 {
			return []byte("-ERR wrong number of arguments for 'set'\r\n")
		}
		key, val := args[1], args[2]
		expireAt := time.Time{}
		for i := 3; i+1 < len(args); i += 2 {
			switch strings.ToUpper(args[i]) {
			case "PX":
				ms, _ := strconv.ParseInt(args[i+1], 10, 64)
				expireAt = time.Now().Add(time.Duration(ms) * time.Millisecond)
			case "EX":
				sec, _ := strconv.ParseInt(args[i+1], 10, 64)
				expireAt = time.Now().Add(time.Duration(sec) * time.Second)
			}
		}
		s.kv[key] = &w3cRedisEntry{value: val}
		delete(s.sets, key)
		if !expireAt.IsZero() {
			s.keyExp[key] = expireAt
		} else {
			delete(s.keyExp, key)
		}
		return []byte("+OK\r\n")
	case "GET":
		if len(args) < 2 {
			return []byte("-ERR wrong number of arguments for 'get'\r\n")
		}
		s.cleanExpiredLocked(args[1])
		entry, ok := s.kv[args[1]]
		if !ok {
			return []byte("$-1\r\n")
		}
		return w3cBulk(entry.value)
	case "DEL":
		var removed int64
		for _, key := range args[1:] {
			s.cleanExpiredLocked(key)
			found := false
			if _, ok := s.kv[key]; ok {
				delete(s.kv, key)
				found = true
			}
			if _, ok := s.sets[key]; ok {
				delete(s.sets, key)
				found = true
			}
			delete(s.keyExp, key)
			if found {
				removed++
			}
		}
		return w3cInt(removed)
	case "EXPIRE", "PEXPIRE":
		if len(args) < 3 {
			return []byte("-ERR wrong number of arguments\r\n")
		}
		if !s.existsLocked(args[1]) {
			return w3cInt(0)
		}
		n, _ := strconv.ParseInt(args[2], 10, 64)
		ttl := time.Duration(n) * time.Second
		if cmd == "PEXPIRE" {
			ttl = time.Duration(n) * time.Millisecond
		}
		s.keyExp[args[1]] = time.Now().Add(ttl)
		return w3cInt(1)
	case "SADD":
		if len(args) < 2 {
			return []byte("-ERR wrong number of arguments\r\n")
		}
		key := args[1]
		s.cleanExpiredLocked(key)
		set, ok := s.sets[key]
		if !ok {
			set = make(map[string]struct{})
			s.sets[key] = set
		}
		var added int64
		for _, m := range args[2:] {
			if _, exists := set[m]; !exists {
				set[m] = struct{}{}
				added++
			}
		}
		return w3cInt(added)
	case "SREM":
		key := args[1]
		s.cleanExpiredLocked(key)
		set := s.sets[key]
		var removed int64
		for _, m := range args[2:] {
			if _, exists := set[m]; exists {
				delete(set, m)
				removed++
			}
		}
		if len(set) == 0 {
			delete(s.sets, key)
		}
		return w3cInt(removed)
	case "EVALSHA":
		return []byte("-NOSCRIPT No matching script\r\n")
	case "EVAL":
		return s.handleEvalLocked(args)
	case "SELECT", "CLIENT":
		return []byte("+OK\r\n")
	default:
		return []byte("-ERR unknown command '" + args[0] + "'\r\n")
	}
}

func (s *w3cRedisServer) handleEvalLocked(args []string) []byte {
	// EVAL script numkeys key [key ...] arg [arg ...]
	if len(args) < 4 {
		return []byte("-ERR wrong number of arguments for 'eval'\r\n")
	}
	script := args[1]
	nkeys, _ := strconv.Atoi(args[2])
	if nkeys < 1 || len(args) < 3+nkeys {
		return []byte("-ERR invalid numkeys\r\n")
	}
	keys := args[3 : 3+nkeys]
	argv := args[3+nkeys:]
	s.scripts = append(s.scripts, script)

	switch {
	case strings.Contains(script, "PEXPIRE"):
		// leaseScript：KEYS[1], ARGV[1]=gateway_id, ARGV[2]=ttl_ms,
		// ARGV[3]=new_record_json, ARGV[4]=expected_fencing_token
		if len(argv) < 4 {
			return []byte("-ERR missing lease args\r\n")
		}
		key := keys[0]
		s.cleanExpiredLocked(key)
		ttlMs, _ := strconv.ParseInt(argv[1], 10, 64)
		cur, ok := s.kv[key]
		if !ok {
			s.kv[key] = &w3cRedisEntry{value: argv[2]}
			s.keyExp[key] = time.Now().Add(time.Duration(ttlMs) * time.Millisecond)
			return w3cInt(1)
		}
		var rec LeaseRecord
		if err := json.Unmarshal([]byte(cur.value), &rec); err != nil {
			return []byte("-ERR bad lease json\r\n")
		}
		expected, _ := strconv.ParseInt(argv[3], 10, 64)
		if rec.GatewayID == argv[0] && rec.FencingToken == expected {
			s.keyExp[key] = time.Now().Add(time.Duration(ttlMs) * time.Millisecond)
			return w3cInt(2)
		}
		return w3cInt(0)
	case strings.Contains(script, "DEL"):
		// releaseLeaseScript：KEYS[1], ARGV[1]=gateway_id, ARGV[2]=fencing_token
		if len(argv) < 2 {
			return []byte("-ERR missing release args\r\n")
		}
		key := keys[0]
		s.cleanExpiredLocked(key)
		cur, ok := s.kv[key]
		if !ok {
			return w3cInt(0)
		}
		var rec LeaseRecord
		if err := json.Unmarshal([]byte(cur.value), &rec); err != nil {
			return []byte("-ERR bad lease json\r\n")
		}
		expected, _ := strconv.ParseInt(argv[1], 10, 64)
		if rec.GatewayID == argv[0] && rec.FencingToken == expected {
			delete(s.kv, key)
			delete(s.keyExp, key)
			return w3cInt(1)
		}
		return w3cInt(0)
	default:
		return []byte("-ERR unsupported script in test server\r\n")
	}
}

func (s *w3cRedisServer) leaseRecord(key string) (LeaseRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanExpiredLocked(key)
	entry, ok := s.kv[key]
	if !ok {
		return LeaseRecord{}, false
	}
	var rec LeaseRecord
	if err := json.Unmarshal([]byte(entry.value), &rec); err != nil {
		return LeaseRecord{}, false
	}
	return rec, true
}

func (s *w3cRedisServer) setLeaseRecord(t *testing.T, key string, rec LeaseRecord) {
	t.Helper()
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kv[key] = &w3cRedisEntry{value: string(b)}
}

func (s *w3cRedisServer) hasKey(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.existsLocked(key)
}

func (s *w3cRedisServer) setMembers(key string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanExpiredLocked(key)
	set := s.sets[key]
	out := make([]string, 0, len(set))
	for m := range set {
		out = append(out, m)
	}
	return out
}

func (s *w3cRedisServer) kvValue(key string) (string, time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanExpiredLocked(key)
	entry, ok := s.kv[key]
	if !ok {
		return "", time.Time{}, false
	}
	return entry.value, s.keyExp[key], true
}

func (s *w3cRedisServer) scriptsSeen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.scripts))
	copy(out, s.scripts)
	return out
}

// ---- Lease tests ----

func TestLeaseScriptFencingMismatchRejectsRenewAndRelease(t *testing.T) {
	srv := newW3CRedis(t)
	rdb := srv.client(t)
	ctx := context.Background()

	var acquires, loses int
	mgr := NewLeaseManager(rdb, "gw-a", []uint32{0}, 3*time.Second, 4, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mgr.OnAcquire = func(context.Context, uint32) { acquires++ }
	mgr.OnLose = func(context.Context, uint32) { loses++ }

	// 首次 tick：原本空闲 -> acquire，返回 1。
	mgr.tick(ctx)
	rec1, ok := srv.leaseRecord(contract.RedisSlotLeasePfx + "0")
	if !ok {
		t.Fatal("slot lease not stored after acquire")
	}
	if rec1.GatewayID != "gw-a" || rec1.FencingToken <= 0 {
		t.Fatalf("unexpected lease record after acquire: %+v", rec1)
	}
	if got := mgr.Held(); len(got) != 1 || got[0] != 0 {
		t.Fatalf("expected held slot [0], got %v", got)
	}
	if acquires != 1 || loses != 0 {
		t.Fatalf("callbacks after acquire: acquire=%d lose=%d", acquires, loses)
	}

	// fencing_token 匹配 -> 续租成功（case 2，不重复 OnAcquire，不丢租约）。
	mgr.tick(ctx)
	if got := mgr.Held(); len(got) != 1 || got[0] != 0 {
		t.Fatalf("matching fencing token should keep lease, held=%v", got)
	}
	if acquires != 1 || loses != 0 {
		t.Fatalf("renew callbacks changed: acquire=%d lose=%d", acquires, loses)
	}

	// 存储记录 fencing_token 被替换（同 gateway_id，仅 token 不匹配）：
	// 续租必须返回 0 -> 丢失本地持有并触发 OnLose，且不得覆盖 Redis 中继任者记录。
	successor := rec1
	successor.FencingToken = rec1.FencingToken + 100
	srv.setLeaseRecord(t, contract.RedisSlotLeasePfx+"0", successor)
	mgr.tick(ctx)
	if got := mgr.Held(); len(got) != 0 {
		t.Fatalf("mismatched fencing token must drop held lease, got %v", got)
	}
	if loses != 1 {
		t.Fatalf("OnLose must fire once on fencing mismatch, got %d", loses)
	}
	stored, ok := srv.leaseRecord(contract.RedisSlotLeasePfx + "0")
	if !ok {
		t.Fatal("mismatched renew must not delete successor lease record")
	}
	if stored.FencingToken != successor.FencingToken {
		t.Fatalf("mismatched renew overwrote successor record: %+v", stored)
	}

	// 释放路径：持有记录与 Redis 当前 fencing_token 不匹配时必须拒绝 DEL。
	rdb2 := srv.client(t)
	mgr2 := NewLeaseManager(rdb2, "gw-b", []uint32{1}, 3*time.Second, 4, slog.New(slog.NewTextHandler(io.Discard, nil)))
	loses2 := 0
	mgr2.OnLose = func(context.Context, uint32) { loses2++ }
	mgr2.tick(ctx)
	recB, ok := srv.leaseRecord(contract.RedisSlotLeasePfx + "1")
	if !ok || recB.GatewayID != "gw-b" {
		t.Fatalf("mgr2 acquire failed: %+v ok=%v", recB, ok)
	}
	staleMeta := recB
	staleMeta.FencingToken = recB.FencingToken + 9
	srv.setLeaseRecord(t, contract.RedisSlotLeasePfx+"1", staleMeta)
	// 让 mgr2.held 仍保留旧 fencing token（真实场景：本实例错过了继任记录变化）。
	mgr2.releaseAll(ctx)
	if !srv.hasKey(contract.RedisSlotLeasePfx + "1") {
		t.Fatal("release with mismatched fencing_token must not DEL lease key")
	}
	afterRelease, _ := srv.leaseRecord(contract.RedisSlotLeasePfx + "1")
	if afterRelease.FencingToken != staleMeta.FencingToken || afterRelease.GatewayID != "gw-b" {
		t.Fatalf("release mutated mismatched lease record: %+v", afterRelease)
	}
	if loses2 != 1 {
		t.Fatalf("mismatched release should surface OnLose, got %d", loses2)
	}

	// 确认实际下发了包含 fencing_token 校验的两个 Lua 脚本。
	scripts := srv.scriptsSeen()
	if len(scripts) < 2 {
		t.Fatalf("expected lease scripts executed, got %d", len(scripts))
	}
	sawRenew, sawRelease := false, false
	for _, src := range scripts {
		if strings.Contains(src, "PEXPIRE") && strings.Contains(src, "rec[\"fencing_token\"] == tonumber(ARGV[4])") {
			sawRenew = true
		}
		if strings.Contains(src, "DEL") && strings.Contains(src, "rec[\"fencing_token\"] == tonumber(ARGV[2])") {
			sawRelease = true
		}
	}
	if !sawRenew || !sawRelease {
		t.Fatalf("lease Lua scripts missing fencing_token guards: renew=%v release=%v", sawRenew, sawRelease)
	}
}

func TestLeaseScriptMatchingFencingRenewExtendsTTL(t *testing.T) {
	srv := newW3CRedis(t)
	rdb := srv.client(t)
	ctx := context.Background()

	mgr := NewLeaseManager(rdb, "gw-a", []uint32{2}, 2*time.Second, 4, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mgr.tick(ctx)
	rec, ok := srv.leaseRecord(contract.RedisSlotLeasePfx + "2")
	if !ok {
		t.Fatal("lease not acquired")
	}
	// 人为把 Redis TTL 压到接近过期，再用匹配 token 续租应刷新 TTL。
	srv.mu.Lock()
	srv.keyExp[contract.RedisSlotLeasePfx+"2"] = time.Now().Add(150 * time.Millisecond)
	srv.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	mgr.tick(ctx)
	got, ok := srv.leaseRecord(contract.RedisSlotLeasePfx + "2")
	if !ok {
		t.Fatal("matching renew unexpectedly lost lease")
	}
	if got.FencingToken != rec.FencingToken || got.GatewayID != "gw-a" {
		t.Fatalf("matching renew changed record: %+v vs %+v", got, rec)
	}
	srv.mu.Lock()
	deadline := srv.keyExp[contract.RedisSlotLeasePfx+"2"]
	srv.mu.Unlock()
	if time.Until(deadline) < time.Second {
		t.Fatalf("matching renew did not extend TTL, remaining=%v", time.Until(deadline))
	}
	if held := mgr.Held(); len(held) != 1 || held[0] != 2 {
		t.Fatalf("matching renew must keep held slot, got %v", held)
	}
}

type failSAddOnceHook struct {
	mu     sync.Mutex
	failed bool
}

func (h *failSAddOnceHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *failSAddOnceHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if cmd.Name() == "sadd" {
			h.mu.Lock()
			if !h.failed {
				h.failed = true
				h.mu.Unlock()
				err := errors.New("injected sadd failure")
				cmd.SetErr(err)
				return err
			}
			h.mu.Unlock()
		}
		return next(ctx, cmd)
	}
}

func (h *failSAddOnceHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func TestLeaseRenewSelfHealsGwSlotsAfterInitialSAddFailureAndEviction(t *testing.T) {
	srv := newW3CRedis(t)
	rdb := srv.client(t)
	ctx := context.Background()
	setKey := contract.RedisGwSlotsPfx + "gw-heal"

	hook := &failSAddOnceHook{}
	rdb.AddHook(hook)
	mgr := NewLeaseManager(rdb, "gw-heal", []uint32{0}, 3*time.Second, 4, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mgr.tick(ctx)
	if _, ok := srv.leaseRecord(contract.RedisSlotLeasePfx + "0"); !ok {
		t.Fatal("lease record should still be acquired despite gwidslots SAdd failure")
	}
	if got := srv.setMembers(setKey); len(got) != 0 {
		t.Fatalf("expected injected first SAdd failure to leave gwidslots empty, got %v", got)
	}

	// 下一次续租（case 2）必须确认并自愈 gwidslots 成员。
	mgr.tick(ctx)
	members := srv.setMembers(setKey)
	if len(members) != 1 || members[0] != "0" {
		t.Fatalf("renew did not self-heal gwidslots membership: %v", members)
	}

	// 模拟 Redis 驱逐该集合：再次续租仍应重建。
	srv.mu.Lock()
	delete(srv.sets, setKey)
	delete(srv.keyExp, setKey)
	srv.mu.Unlock()
	mgr.tick(ctx)
	members = srv.setMembers(setKey)
	if len(members) != 1 || members[0] != "0" {
		t.Fatalf("renew after eviction did not rebuild gwidslots membership: %v", members)
	}
	if held := mgr.Held(); len(held) != 1 || held[0] != 0 {
		t.Fatalf("held slot changed: %v", held)
	}
}
