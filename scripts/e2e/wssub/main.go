// wssub subscribes to ws-gateway symbols and channels and summarizes received frames.
// Usage: go run ./scripts/e2e/wssub -secret dev-jwt-secret -duration 100s
package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"time"

	"github.com/gorilla/websocket"
)

func main() {
	addr := flag.String("addr", "ws://127.0.0.1:23024/ws", "ws-gateway WebSocket URL")
	secret := flag.String("secret", "dev-jwt-secret", "HS256 JWT secret")
	uid := flag.String("uid", "00000000-0000-7000-8000-000000000001", "user UUIDv7")
	duration := flag.Duration("duration", 90*time.Second, "subscription duration")
	flag.Parse()

	token := signJWT(*secret, *uid)
	url := *addr + "?token=" + token
	c, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		fmt.Println("dial:", err)
		return
	}
	defer c.Close()

	sub, _ := json.Marshal(map[string]any{
		"type":     "sub",
		"symbols":  []string{"A_SHARE:600000"},
		"channels": []string{"kline@1m", "quote@3s"},
	})
	if err := c.WriteMessage(websocket.TextMessage, sub); err != nil {
		fmt.Println("sub:", err)
		return
	}
	fmt.Println("subscribed: A_SHARE:600000 channels=[kline@1m quote@3s]")

	deadline := time.Now().Add(*duration)
	_ = c.SetReadDeadline(deadline)
	n := map[string]int{}
	for time.Now().Before(deadline) {
		_, msg, err := c.ReadMessage()
		if err != nil {
			fmt.Println("read:", err)
			return
		}
		var envelope struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		}
		_ = json.Unmarshal(msg, &envelope)
		n[envelope.Type]++
	}
	fmt.Printf("counts: quotes=%d kline=%d alert=%d other=%d\n",
		n["quote"], n["kline"], n["alert"], n[""]+n["sys"]+n["pong"])
}

func base64RawURL(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func hmacSha256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

func signJWT(secret string, uid string) string {
	b64 := func(b []byte) string { return base64RawURL(b) }
	now := time.Now().Unix()
	head := b64([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload := b64([]byte(fmt.Sprintf(`{"uid":"%s","sub":"%s","exp":%d,"typ":"access","key":"hqweb-key"}`, uid, uid, now+3600)))
	mac := hmacSha256([]byte(secret), head+"."+payload)
	return head + "." + payload + "." + b64(mac)
}
