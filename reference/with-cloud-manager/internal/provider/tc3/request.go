package tc3

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"time"
)

type Credentials struct {
	ID, Key, Token string
}

// NewJSONRequest 使用 TC3 对腾讯云 API 的 POST JSON 请求签名。
func NewJSONRequest(ctx context.Context, service, region, action, version string, body []byte, credential Credentials, now time.Time, clientName string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+service+".tencentcloudapi.com/", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	date, timestamp := now.UTC().Format("2006-01-02"), strconv.FormatInt(now.Unix(), 10)
	const contentType = "application/json; charset=utf-8"
	headers := "content-type;host"
	canonicalHeaders := "content-type:" + contentType + "\nhost:" + req.URL.Host + "\n"
	if clientName != "" {
		req.Header.Set("X-TC-RequestClient", clientName)
		req.Header.Set("User-Agent", clientName)
		headers += ";x-tc-requestclient"
		canonicalHeaders += "x-tc-requestclient:" + clientName + "\n"
	}
	const algorithm = "TC3-HMAC-SHA256"
	canonical := "POST\n/\n\n" + canonicalHeaders + "\n" + headers + "\n" + digest(body)
	scope := date + "/" + service + "/tc3_request"
	key := sign(sign(sign([]byte("TC3"+credential.Key), date), service), "tc3_request")
	sig := hex.EncodeToString(sign(key, algorithm+"\n"+timestamp+"\n"+scope+"\n"+digest([]byte(canonical))))
	req.Header.Set("Authorization", algorithm+" Credential="+credential.ID+"/"+scope+", SignedHeaders="+headers+", Signature="+sig)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-TC-Action", action)
	req.Header.Set("X-TC-Version", version)
	req.Header.Set("X-TC-Timestamp", timestamp)
	if region != "" {
		req.Header.Set("X-TC-Region", region)
	}
	if credential.Token != "" {
		req.Header.Set("X-TC-Token", credential.Token)
	}
	return req, nil
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func sign(key []byte, data string) []byte {
	hash := hmac.New(sha256.New, key)
	hash.Write([]byte(data))
	return hash.Sum(nil)
}
