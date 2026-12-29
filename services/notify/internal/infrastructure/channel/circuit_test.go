package channel

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/redis/go-redis/v9"
)

type miniRedis struct {
	mu       sync.Mutex
	counts   map[string]int64
	commands []string
}

func startMiniRedis(t *testing.T) (*redis.Client, *miniRedis) {
	t.Helper()
	mr := &miniRedis{counts: make(map[string]int64)}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				br := bufio.NewReader(conn)
				for {
					args, err := readRESP(br)
					if err != nil {
						return
					}
					if len(args) == 0 {
						continue
					}
					cmd := strings.ToUpper(args[0])
					if cmd == "HELLO" {
						_, _ = conn.Write([]byte("*0\r\n"))
						continue
					}
					if cmd == "CLIENT" {
						_, _ = conn.Write([]byte("+OK\r\n"))
						continue
					}
					mr.mu.Lock()
					mr.commands = append(mr.commands, cmd)
					switch cmd {
					case "INCR":
						mr.counts[args[1]]++
						v := mr.counts[args[1]]
						mr.mu.Unlock()
						fmt.Fprintf(conn, ":%d\r\n", v)
					case "DECR":
						mr.counts[args[1]]--
						v := mr.counts[args[1]]
						mr.mu.Unlock()
						fmt.Fprintf(conn, ":%d\r\n", v)
					case "GET":
						v, ok := mr.counts[args[1]]
						mr.mu.Unlock()
						if !ok {
							_, _ = conn.Write([]byte("$-1\r\n"))
						} else {
							s := strconv.FormatInt(v, 10)
							fmt.Fprintf(conn, "$%d\r\n%s\r\n", len(s), s)
						}
					case "MGET":
						keys := args[1:]
						var sb strings.Builder
						fmt.Fprintf(&sb, "*%d\r\n", len(keys))
						for _, k := range keys {
							v, ok := mr.counts[k]
							if !ok {
								sb.WriteString("$-1\r\n")
							} else {
								s := strconv.FormatInt(v, 10)
								fmt.Fprintf(&sb, "$%d\r\n%s\r\n", len(s), s)
							}
						}
						mr.mu.Unlock()
						_, _ = conn.Write([]byte(sb.String()))
					case "EXPIRE":
						mr.mu.Unlock()
						_, _ = conn.Write([]byte(":1\r\n"))
					default:
						mr.mu.Unlock()
						_, _ = conn.Write([]byte("+OK\r\n"))
					}
				}
			}(c)
		}
	}()
	rdb := redis.NewClient(&redis.Options{
		Addr: ln.Addr().String(), Protocol: 2, DisableIdentity: true, MaxRetries: -1,
	})
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb, mr
}

func readRESP(br *bufio.Reader) ([]string, error) {
	line, err := br.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimRight(line, "\r\n")
	if !strings.HasPrefix(line, "*") {
		return strings.Fields(line), nil
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, n)
	for i := 0; i < n; i++ {
		hdr, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		l, err := strconv.Atoi(strings.TrimRight(hdr[1:], "\r\n"))
		if err != nil {
			return nil, err
		}
		buf := make([]byte, l+2)
		if _, err := io.ReadFull(br, buf); err != nil {
			return nil, err
		}
		args = append(args, string(buf[:l]))
	}
	return args, nil
}

func TestCircuitBreakerConfirmPipelineAndUserDailyLimit(t *testing.T) {
	rdb, mr := startMiniRedis(t)
	cb := NewCircuitBreaker(rdb, Limits{MailDaily: 10})
	cb.Confirm(context.Background(), "mail", "u-1")

	mr.mu.Lock()
	cmds := append([]string(nil), mr.commands...)
	mr.mu.Unlock()
	if len(cmds) != 4 || cmds[0] != "INCR" || cmds[1] != "EXPIRE" || cmds[2] != "INCR" || cmds[3] != "EXPIRE" {
		t.Fatalf("Confirm pipeline commands = %v, want [INCR EXPIRE INCR EXPIRE]", cmds)
	}

	ok1, err := cb.AcquireUserDaily(context.Background(), "u-1", 2)
	ok2, err2 := cb.AcquireUserDaily(context.Background(), "u-1", 2)
	ok3, err3 := cb.AcquireUserDaily(context.Background(), "u-1", 2)
	if err != nil || err2 != nil || err3 != nil || !ok1 || !ok2 || ok3 {
		t.Fatalf("user daily quota mismatch: ok=(%v,%v,%v) err=(%v,%v,%v)", ok1, ok2, ok3, err, err2, err3)
	}
	cb.ReleaseUserDaily(context.Background(), "u-1")
}

func TestCircuitBreakerAllowUsesSingleMGet(t *testing.T) {
	rdb, mr := startMiniRedis(t)
	cb := NewCircuitBreaker(rdb, Limits{MailDaily: 10, MailUserDaily: 2})
	if !cb.Allow(context.Background(), "mail", "u-1") {
		t.Fatal("initial Allow should succeed")
	}
	mr.mu.Lock()
	cmds := append([]string(nil), mr.commands...)
	mr.mu.Unlock()
	if len(cmds) != 1 || cmds[0] != "MGET" {
		t.Fatalf("Allow commands = %v, want single [MGET]", cmds)
	}
	cb.Confirm(context.Background(), "mail", "u-1")
	cb.Confirm(context.Background(), "mail", "u-1")
	if cb.Allow(context.Background(), "mail", "u-1") {
		t.Fatal("Allow should reject when MailUserDaily reached")
	}
}
