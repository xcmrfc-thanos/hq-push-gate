package application

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/notify/internal/infrastructure/channel"
)

func fakeRedisCounter(t *testing.T, value int64) *redis.Client {
	t.Helper()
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
					args, err := readRESPCommand(br)
					if err != nil {
						return
					}
					if len(args) == 0 {
						continue
					}
					switch strings.ToUpper(args[0]) {
					case "HELLO":
						_, _ = conn.Write([]byte("*0\r\n"))
					case "GET":
						v := strconv.FormatInt(value, 10)
						fmt.Fprintf(conn, "$%d\r\n%s\r\n", len(v), v)
					case "MGET":
						v := strconv.FormatInt(value, 10)
						var sb strings.Builder
						fmt.Fprintf(&sb, "*%d\r\n", len(args)-1)
						for range args[1:] {
							fmt.Fprintf(&sb, "$%d\r\n%s\r\n", len(v), v)
						}
						_, _ = conn.Write([]byte(sb.String()))
					case "PING":
						_, _ = conn.Write([]byte("+PONG\r\n"))
					default:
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
	return rdb
}

func readRESPCommand(br *bufio.Reader) ([]string, error) {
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

func TestMailQuotaExceededSkipsMailSend(t *testing.T) {
	rdb := fakeRedisCounter(t, 1)
	breaker := channel.NewCircuitBreaker(rdb, channel.Limits{MailDaily: 1})
	store := &fakeDispatchStore{vip: &VipRow{PlanType: "free", ChannelDefault: "email"}, email: "u@example.com"}
	mail := &fakeChSender{name: "mail"}
	d := NewDispatcher(store, testRegistry(mail, nil, nil, nil, nil), breaker, DispatchConfig{MajorPct: 9.8},
		obs.NewLogger("test"), obs.NewMetrics())
	d.Dispatch(context.Background(), delivery(), "rule-1", "", "")
	if mail.n != 0 {
		t.Fatalf("mail quota exceeded must not call mail.Send, got %d", mail.n)
	}
}

func TestQuotaGuardEnforcesVipDailyPushLimit(t *testing.T) {
	mail := &fakeChSender{name: "mail"}
	d, _ := newTestDispatcher(&VipRow{PlanType: "free", ChannelDefault: "email", DailyPushLimit: 2}, nil, mail, nil, nil, nil)
	for i := 0; i < 4; i++ {
		ev := delivery()
		ev.EventId = fmt.Sprintf("evt-limit-%d", i)
		d.Dispatch(context.Background(), ev, "rule-1", "", "")
	}
	if mail.n != 2 {
		t.Fatalf("VipRow.DailyPushLimit=2 must cap sends at 2, got %d", mail.n)
	}
}
