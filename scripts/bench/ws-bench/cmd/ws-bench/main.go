// ws-bench simulates concurrent WebSocket clients subscribing to quotes, klines, and alert ACKs.
package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

type serverMsg struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

type quoteData []struct {
	Symbol string  `json:"symbol"`
	Last   float64 `json:"last"`
	Pct    float64 `json:"pct"`
	TS     int64   `json:"ts"`
}

type alertData struct {
	DeliveryID string `json:"deliveryId"`
	EventID    string `json:"eventId"`
	RuleID     string `json:"ruleId"`
	Symbol     string `json:"symbol"`
	Title      string `json:"title"`
	TS         int64  `json:"ts"`
}

func main() {
	addr := flag.String("addr", "ws://127.0.0.1:23024/ws", "ws-gateway WebSocket URL")
	users := flag.Int("users", 100, "concurrent client connections")
	symbols := flag.Int("symbols", 5, "subscribed symbols per connection")
	duration := flag.Duration("duration", 60*time.Second, "benchmark duration")
	tokenPrefix := flag.String("token", "dev-token-", "dev token prefix when secret is empty")
	secret := flag.String("secret", "", "HS256 JWT secret matching ws-gateway")
	channels := flag.String("channels", "", "comma-separated channels (e.g. kline@1m,quote@3s)")
	flag.Parse()

	var quotes, alerts, acks, klines, conns int64
	var wg sync.WaitGroup
	stop := make(chan struct{})

	for u := 1; u <= *users; u++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			uid := benchUUID(n)
			token := *tokenPrefix + uid
			if *secret != "" {
				token = signJWT(*secret, uid)
			}
			q := url.Values{}
			q.Set("token", token)
			attempt := uint(0)
			for {
				select {
				case <-stop:
					return
				default:
				}
				c, _, err := websocket.DefaultDialer.Dial(*addr+"?"+q.Encode(), nil)
				if err != nil {
					if attempt == 0 {
						log.Printf("dial failed (uid=%s): %v", uid, err)
					}
					backoff := time.Duration(1<<min(attempt, 6)) * time.Second
					select {
					case <-stop:
						return
					case <-time.After(backoff):
					}
					attempt++
					continue
				}
				attempt = 0
				atomic.AddInt64(&conns, 1)
				runConn(c, uid, *symbols, *channels, &quotes, &alerts, &acks, &klines, stop)
				atomic.AddInt64(&conns, -1)
			}
		}(u)
	}

	time.Sleep(*duration)
	close(stop)
	wg.Wait()
	log.Printf("ws-bench done: conns=%d quotes=%d klines=%d alerts=%d acks=%d", conns, quotes, klines, alerts, acks)
}

func runConn(c *websocket.Conn, uid string, nSymbols int, channels string, quotes, alerts, acks, klines *int64, stop <-chan struct{}) {
	defer c.Close()
	connStop := make(chan struct{})
	defer close(connStop)

	var writeMu sync.Mutex
	writeJSON := func(payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return c.WriteMessage(websocket.TextMessage, payload)
	}

	subs := make([]string, 0, nSymbols)
	for i := 0; i < nSymbols; i++ {
		subs = append(subs, fmt.Sprintf("A_SHARE:%06d", 600000+i))
	}
	subMap := map[string]any{"type": "sub", "symbols": subs}
	if channels != "" {
		subMap["channels"] = strings.Split(channels, ",")
	}
	sub, _ := json.Marshal(subMap)
	_ = writeJSON(sub)

	go func() {
		ping, _ := json.Marshal(map[string]string{"type": "ping"})
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-connStop:
				return
			case <-t.C:
				if err := writeJSON(ping); err != nil {
					return
				}
			}
		}
	}()

	for {
		select {
		case <-stop:
			return
		default:
		}
		_ = c.SetReadDeadline(time.Now().Add(90 * time.Second))
		_, data, err := c.ReadMessage()
		if err != nil {
			log.Printf("read failed (uid=%s): %v", uid, err)
			return
		}
		var m serverMsg
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m.Type {
		case "quote":
			var q quoteData
			if json.Unmarshal(m.Data, &q) == nil {
				atomic.AddInt64(quotes, int64(len(q)))
			}
		case "kline":
			atomic.AddInt64(klines, 1)
		case "alert":
			var a alertData
			if json.Unmarshal(m.Data, &a) == nil {
				atomic.AddInt64(alerts, 1)
				ack, _ := json.Marshal(map[string]string{"type": "ack", "deliveryId": a.DeliveryID})
				_ = writeJSON(ack)
				atomic.AddInt64(acks, 1)
			}
		}
		if rand.Intn(1000) == 0 {
			return
		}
	}
}

func benchUUID(n int) string {
	return fmt.Sprintf("01900000-0000-7000-8000-%012x", n)
}

func signJWT(secret string, uid string) string {
	b64 := func(b []byte) string {
		return base64.RawURLEncoding.EncodeToString(b)
	}
	now := time.Now().Unix()
	head := b64([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload := b64([]byte(fmt.Sprintf(`{"uid":"%s","sub":"%s","exp":%d,"typ":"access","key":"hqweb-key"}`, uid, uid, now+3600)))
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(head + "." + payload))
	return head + "." + payload + "." + b64(mac.Sum(nil))
}

func min(a, b uint) uint {
	if a < b {
		return a
	}
	return b
}
