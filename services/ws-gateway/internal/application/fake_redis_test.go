package application

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

type fakeRedisEntry struct {
	value string
}

// fakeRedisServer 轻量进程内 RESP 测试服务器，覆盖单测所需的常用 Redis 命令与 Lua 脚本语义。
type fakeRedisServer struct {
	ln net.Listener

	mu      sync.Mutex
	kv      map[string]*fakeRedisEntry
	sets    map[string]map[string]struct{}
	keyExp  map[string]time.Time
	scripts []string
	conns   map[net.Conn]struct{}
}

func newFakeRedis(t *testing.T) *fakeRedisServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake redis: %v", err)
	}
	s := &fakeRedisServer{
		ln:     ln,
		kv:     make(map[string]*fakeRedisEntry),
		sets:   make(map[string]map[string]struct{}),
		keyExp: make(map[string]time.Time),
		conns:  make(map[net.Conn]struct{}),
	}
	go s.acceptLoop()
	t.Cleanup(s.Close)
	return s
}

func (s *fakeRedisServer) Close() {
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

func (s *fakeRedisServer) client(t *testing.T) *redis.Client {
	t.Helper()
	rdb := redis.NewClient(&redis.Options{
		Addr:             s.ln.Addr().String(),
		Protocol:         2,
		DisableIdentity:  true,
		DisableIndentity: true,
		MaxRetries:       -1,
		DialTimeout:      time.Second,
		ReadTimeout:      time.Second,
		WriteTimeout:     time.Second,
	})
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb
}

func (s *fakeRedisServer) acceptLoop() {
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

func (s *fakeRedisServer) handleConn(c net.Conn) {
	defer func() {
		_ = c.Close()
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
	}()
	r := bufio.NewReaderSize(c, 1<<20)
	w := bufio.NewWriterSize(c, 1<<20)
	for {
		args, err := readRESPCommand(r)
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

func readRESPCommand(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimRight(line, "\r\n")
	if len(line) == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	if line[0] != '*' {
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

func respBulk(s string) []byte {
	return []byte("$" + strconv.Itoa(len(s)) + "\r\n" + s + "\r\n")
}

func respArray(vals []string) []byte {
	var b strings.Builder
	b.WriteString("*" + strconv.Itoa(len(vals)) + "\r\n")
	for _, v := range vals {
		b.Write(respBulk(v))
	}
	return []byte(b.String())
}

func respInt(n int64) []byte {
	return []byte(":" + strconv.FormatInt(n, 10) + "\r\n")
}

func (s *fakeRedisServer) cleanExpiredLocked(key string) {
	if deadline, ok := s.keyExp[key]; ok && !time.Now().Before(deadline) {
		delete(s.keyExp, key)
		delete(s.kv, key)
		delete(s.sets, key)
	}
}

func (s *fakeRedisServer) existsLocked(key string) bool {
	s.cleanExpiredLocked(key)
	if _, ok := s.kv[key]; ok {
		return true
	}
	_, ok := s.sets[key]
	return ok
}

func (s *fakeRedisServer) handleCommand(args []string) []byte {
	if len(args) == 0 {
		return []byte("-ERR empty command\r\n")
	}
	cmd := strings.ToUpper(args[0])
	s.mu.Lock()
	defer s.mu.Unlock()
	switch cmd {
	case "HELLO":
		return respArray([]string{"server", "fake", "proto", "2"})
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
		s.kv[key] = &fakeRedisEntry{value: val}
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
		return respBulk(entry.value)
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
		return respInt(removed)
	case "EXPIRE", "PEXPIRE":
		if len(args) < 3 {
			return []byte("-ERR wrong number of arguments\r\n")
		}
		if !s.existsLocked(args[1]) {
			return respInt(0)
		}
		n, _ := strconv.ParseInt(args[2], 10, 64)
		ttl := time.Duration(n) * time.Second
		if cmd == "PEXPIRE" {
			ttl = time.Duration(n) * time.Millisecond
		}
		s.keyExp[args[1]] = time.Now().Add(ttl)
		return respInt(1)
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
		return respInt(added)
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
		return respInt(removed)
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

func (s *fakeRedisServer) handleEvalLocked(args []string) []byte {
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
		if len(argv) < 4 {
			return []byte("-ERR missing lease args\r\n")
		}
		key := keys[0]
		s.cleanExpiredLocked(key)
		ttlMs, _ := strconv.ParseInt(argv[1], 10, 64)
		cur, ok := s.kv[key]
		if !ok {
			s.kv[key] = &fakeRedisEntry{value: argv[2]}
			s.keyExp[key] = time.Now().Add(time.Duration(ttlMs) * time.Millisecond)
			return respInt(1)
		}
		var rec LeaseRecord
		if err := json.Unmarshal([]byte(cur.value), &rec); err != nil {
			return []byte("-ERR bad lease json\r\n")
		}
		expected, _ := strconv.ParseInt(argv[3], 10, 64)
		if rec.GatewayID == argv[0] && rec.FencingToken == expected {
			s.keyExp[key] = time.Now().Add(time.Duration(ttlMs) * time.Millisecond)
			return respInt(2)
		}
		return respInt(0)
	case strings.Contains(script, "cjson.decode") && strings.Contains(script, "DEL"):
		if len(argv) < 2 {
			return []byte("-ERR missing release args\r\n")
		}
		key := keys[0]
		s.cleanExpiredLocked(key)
		cur, ok := s.kv[key]
		if !ok {
			return respInt(0)
		}
		var rec LeaseRecord
		if err := json.Unmarshal([]byte(cur.value), &rec); err != nil {
			return []byte("-ERR bad lease json\r\n")
		}
		expected, _ := strconv.ParseInt(argv[1], 10, 64)
		if rec.GatewayID == argv[0] && rec.FencingToken == expected {
			delete(s.kv, key)
			delete(s.keyExp, key)
			return respInt(1)
		}
		return respInt(0)
	case strings.Contains(script, "DEL"):
		if len(argv) < 1 {
			return []byte("-ERR missing remove conn args\r\n")
		}
		key := keys[0]
		s.cleanExpiredLocked(key)
		cur, ok := s.kv[key]
		if !ok || cur.value != argv[0] {
			return respInt(0)
		}
		delete(s.kv, key)
		delete(s.keyExp, key)
		return respInt(1)
	default:
		return []byte("-ERR unsupported script in test server\r\n")
	}
}

func (s *fakeRedisServer) leaseRecord(key string) (LeaseRecord, bool) {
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

func (s *fakeRedisServer) setLeaseRecord(t *testing.T, key string, rec LeaseRecord) {
	t.Helper()
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kv[key] = &fakeRedisEntry{value: string(b)}
}

func (s *fakeRedisServer) hasKey(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.existsLocked(key)
}

func (s *fakeRedisServer) setMembers(key string) []string {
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

func (s *fakeRedisServer) kvValue(key string) (string, time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanExpiredLocked(key)
	entry, ok := s.kv[key]
	if !ok {
		return "", time.Time{}, false
	}
	return entry.value, s.keyExp[key], true
}

func (s *fakeRedisServer) scriptsSeen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.scripts))
	copy(out, s.scripts)
	return out
}
