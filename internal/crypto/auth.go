package crypto

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	HeaderCluster   = "X-Hop-Cluster"
	HeaderTimestamp = "X-Hop-Timestamp"
	HeaderSignature = "X-Hop-Signature"
	HeaderNodeID    = "X-Hop-Node"

	maxClockSkew = 5 * time.Minute
)

// RandomHex returns n cryptographically secure random bytes as lowercase hex.
func RandomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// RandomID returns a prefixed random identifier such as "th_a1b2c3d4e5f6".
func RandomID(prefix string) string {
	s, err := RandomHex(6)
	if err != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return prefix + "_" + s
}

// RandomPIN generates a 6-digit numeric pairing PIN.
func RandomPIN() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return fmt.Sprintf("%06d", time.Now().UnixNano()%1000000)
	}
	return fmt.Sprintf("%06d", n.Int64())
}

// EqualConstantTime compares two secrets in constant time.
func EqualConstantTime(a, b string) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// Sign computes an HMAC-SHA256 signature for an HTTP request.
func Sign(secret, method, path, timestamp string, body []byte) string {
	bodyHash := sha256.Sum256(body)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strings.ToUpper(method)))
	mac.Write([]byte("\n"))
	mac.Write([]byte(path))
	mac.Write([]byte("\n"))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("\n"))
	mac.Write([]byte(hex.EncodeToString(bodyHash[:])))
	return hex.EncodeToString(mac.Sum(nil))
}

// ApplyHeaders signs an outgoing HTTP request with cluster authentication headers.
func ApplyHeaders(req *http.Request, clusterID, nodeID, secret string, body []byte) {
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	sig := Sign(secret, req.Method, req.URL.Path, ts, body)
	req.Header.Set(HeaderCluster, clusterID)
	req.Header.Set(HeaderNodeID, nodeID)
	req.Header.Set(HeaderTimestamp, ts)
	req.Header.Set(HeaderSignature, sig)
}

// VerifyRequest checks cluster ID, timestamp freshness, and HMAC signature.
func VerifyRequest(r *http.Request, expectedClusterID, secret string, body []byte) error {
	cluster := r.Header.Get(HeaderCluster)
	if !EqualConstantTime(cluster, expectedClusterID) {
		return fmt.Errorf("cluster mismatch")
	}
	tsStr := r.Header.Get(HeaderTimestamp)
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid timestamp")
	}
	diff := time.Since(time.Unix(ts, 0))
	if diff < -maxClockSkew || diff > maxClockSkew {
		return fmt.Errorf("request timestamp expired")
	}
	gotSig := r.Header.Get(HeaderSignature)
	wantSig := Sign(secret, r.Method, r.URL.Path, tsStr, body)
	if !EqualConstantTime(gotSig, wantSig) {
		return fmt.Errorf("invalid signature")
	}
	return nil
}
