package cloudtest

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/provider"
)

const (
	fixtureBucketOld  = "2025-01-01T10:00:00Z"
	fixtureBucketNew  = "2025-01-02T10:00:00Z"
	fixtureBucketHost = "discarded-bucket-connection.example.test"
	fixtureOBSAccess  = "obs-fixture-access"
	fixtureOBSSecret  = "obs-fixture-secret"
	fixtureOBSToken   = "obs-fixture-security-token"
)

type bucketFixture struct {
	vpcCreationFixture
	command, product, name, location string
	firstReads                       atomic.Int32
	writeCredentials                 atomic.Int32
	mode                             atomic.Int32
	recreated                        atomic.Bool
	versionMode                      atomic.Int32
	replicationMode                  atomic.Int32
	lifecycleMode                    atomic.Int32
	retentionMode                    atomic.Int32
	objectWormReads                  atomic.Int32
	encryptionMode                   atomic.Int32
	names                            []string
	settingFault                     func(http.ResponseWriter, *http.Request, string) bool
	putVersioning                    func(http.ResponseWriter, *http.Request)
	putEncryption                    func(http.ResponseWriter, *http.Request)
	putPublicAccessBlock             func(http.ResponseWriter, *http.Request)
	beforeList                       atomic.Pointer[func(context.Context) error]
}

func (f *bucketFixture) changeDuringBucketRead(readNumber int32, change func(context.Context) error) {
	initial := f.firstReads.Load()
	var hook func(context.Context) error
	hook = func(ctx context.Context) error {
		if f.firstReads.Load() == initial+readNumber && f.beforeList.CompareAndSwap(&hook, nil) {
			return change(ctx)
		}
		return nil
	}
	f.beforeList.Store(&hook)
}

func (f *bucketFixture) serveBuckets(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Host == "sts.tencentcloudapi.com" && f.tencent(t, w, r) ||
		r.Host == "sts.aliyuncs.com" && f.alibaba(t, w, r) ||
		r.URL.Path == "/v3/auth/tokens" && f.huawei(t, w, r) {
		return
	}

	if f.vendor == provider.HuaweiECS && r.Host == "iam.myhuaweicloud.com" && r.URL.Path == "/v3.0/OS-CREDENTIAL/securitytokens" {
		body, err := io.ReadAll(r.Body)
		policy := string(body)
		list := strings.Contains(policy, `"Action":["obs:bucket:ListAllMyBuckets"],"Resource":["OBS:*:*:bucket:*"]`)
		readSetting := slices.ContainsFunc(f.settingNames(), func(name string) bool {
			return strings.Contains(policy, `"Action":["obs:bucket:GetBucketVersioning"],"Resource":["OBS:*:*:bucket:`+name+`"]`) ||
				strings.Contains(policy, `"Action":["obs:bucket:GetReplicationConfiguration"],"Resource":["OBS:*:*:bucket:`+name+`"]`) ||
				strings.Contains(policy, `"Action":["obs:bucket:GetLifecycleConfiguration"],"Resource":["OBS:*:*:bucket:`+name+`"]`) ||
				strings.Contains(policy, `"Action":["obs:bucket:GetBucketObjectLockConfiguration"],"Resource":["OBS:*:*:bucket:`+name+`"]`) ||
				strings.Contains(policy, `"Action":["obs:bucket:GetEncryptionConfiguration"],"Resource":["OBS:*:*:bucket:`+name+`"]`) ||
				strings.Contains(policy, `"Action":["obs:bucket:GetBucketAcl"],"Resource":["OBS:*:*:bucket:`+name+`"]`) ||
				strings.Contains(policy, `"Action":["obs:bucket:GetBucketPublicAccessBlock"],"Resource":["OBS:*:*:bucket:`+name+`"]`)
		})
		writeSetting := slices.ContainsFunc(f.settingNames(), func(name string) bool {
			return (f.putEncryption != nil && strings.Contains(policy, `"Action":["obs:bucket:PutEncryptionConfiguration"],"Resource":["OBS:*:*:bucket:`+name+`"]`)) ||
				(f.putVersioning != nil && strings.Contains(policy, `"Action":["obs:bucket:PutBucketVersioning"],"Resource":["OBS:*:*:bucket:`+name+`"]`)) ||
				(f.putPublicAccessBlock != nil && strings.Contains(policy, `"Action":["obs:bucket:PutBucketPublicAccessBlock"],"Resource":["OBS:*:*:bucket:`+name+`"]`))
		})
		if err != nil || r.Method != http.MethodPost || r.Header.Get("X-Auth-Token") != fixtureHuaweiIAM ||
			!strings.Contains(policy, `"duration_seconds":900`) || strings.Count(policy, `"Effect":"Allow"`) != 1 ||
			(!list && !readSetting && !writeSetting) {
			t.Error("invalid OBS temporary credential request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if writeSetting {
			f.writeCredentials.Add(1)
		}
		w.WriteHeader(http.StatusCreated)
		testsupport.WriteJSON(t, w, map[string]any{"credential": map[string]string{
			"access": fixtureOBSAccess, "secret": fixtureOBSSecret, "securitytoken": fixtureOBSToken,
			"expires_at": time.Now().Add(14 * time.Minute).UTC().Format(time.RFC3339),
		}})
		return
	}

	query := r.URL.Query()
	if query.Has("versioning") || query.Has("encryption") || query.Has("acl") || query.Has("publicAccessBlock") || query.Has("replication") || query.Has("lifecycle") || query.Has("object-lock") || query.Has("worm") || query.Has("objectWorm") {
		f.serveBucketSetting(t, w, r)
		return
	}
	marker := query.Get("marker")
	valid := r.Method == http.MethodGet && r.URL.Path == "/"
	if f.vendor != provider.HuaweiECS {
		valid = valid && query.Get("max-keys") == "100" && (marker == "" || marker == "fixture-next")
	}
	switch f.vendor {
	case provider.TencentCVM:
		valid = valid && r.Host == "service.cos.myqcloud.com" && validFixtureCOSBucketSignature(r)
	case provider.AlibabaECS:
		valid = valid && r.Host == "oss-"+f.region+".aliyuncs.com" && validFixtureOSSBucketSignature(r, f.region)
	case provider.HuaweiECS:
		valid = valid && r.Host == "obs."+f.region+".myhuaweicloud.com" && r.URL.RawQuery == "" && validFixtureOBSBucketSignature(r)
	}
	if !valid {
		t.Errorf("unexpected object bucket request (%s, %s)", r.Method, r.Host)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if marker == "" {
		f.firstReads.Add(1)
		if hook := f.beforeList.Load(); hook != nil {
			if err := (*hook)(r.Context()); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}
	}
	mode := f.mode.Load()
	if mode == 1 && (marker != "" || f.vendor == provider.HuaweiECS) {
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	if mode == 3 && (marker != "" || f.vendor == provider.HuaweiECS) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	owner := f.account
	if f.vendor == provider.TencentCVM {
		owner = "qcs::cam::uin/" + owner + ":uin/" + owner
	}
	if mode == 2 {
		owner = "wrong-scope-owner"
	}
	created := fixtureBucketOld
	if f.recreated.Load() {
		created = fixtureBucketNew
	}
	name, next := f.name, ""
	if marker != "" {
		name = strings.Replace(name, "first", "second", 1)
		created = fixtureBucketOld
	} else if f.vendor != provider.HuaweiECS {
		next = "fixture-next"
	}
	location, region, kind, class := f.location, "", "", ""
	switch f.vendor {
	case provider.TencentCVM:
		kind = "cos"
	case provider.AlibabaECS:
		location, region, class = "oss-"+location, f.location, "Standard"
	case provider.HuaweiECS:
		kind = "OBJECT"
	}
	w.Header().Set("Content-Type", "application/xml")
	names := []string{name}
	if len(f.names) > 0 {
		names = f.names
		if f.vendor != provider.HuaweiECS {
			if marker == "" {
				names = names[:len(names)/2]
			} else {
				names = names[len(names)/2:]
			}
		}
	}
	var buckets strings.Builder
	for _, item := range names {
		stamp := created
		if len(f.names) > 0 && item != f.name {
			stamp = fixtureBucketOld
		}
		_, _ = fmt.Fprintf(&buckets, `<Bucket><Name>%s</Name><Location>%s</Location><Region>%s</Region>
    <CreationDate>%s</CreationDate><BucketType>%s</BucketType><StorageClass>%s</StorageClass>
	<ExtranetEndpoint>%s</ExtranetEndpoint></Bucket>`, item, location, region, stamp, kind, class, fixtureBucketHost)
	}
	_, err := fmt.Fprintf(w, `<?xml version="1.0"?>
<ListAllMyBucketsResult><Owner><ID>%s</ID><DisplayName>%s</DisplayName></Owner>
  <Marker>%s</Marker><IsTruncated>%t</IsTruncated><NextMarker>%s</NextMarker>
  <Buckets>%s</Buckets></ListAllMyBucketsResult>`,
		owner, fixtureBucketHost, marker, next != "", next, buckets.String())
	if err != nil {
		t.Error(err)
	}
}

func (f *bucketFixture) settingNames() []string {
	if len(f.names) > 0 {
		return f.names
	}
	return []string{f.name}
}

func fixtureBucketMAC(algorithm func() hash.Hash, key []byte, payload string) []byte {
	h := hmac.New(algorithm, key)
	_, _ = h.Write([]byte(payload))
	return h.Sum(nil)
}

func validFixtureCOSBucketSignature(r *http.Request) bool {
	queryNames := "max-keys"
	if r.URL.Query().Has("marker") {
		queryNames = "marker;max-keys"
	}
	return validFixtureCOSSignature(r, queryNames)
}

func validFixtureCOSSignature(r *http.Request, queryNames string) bool {
	auth := make(url.Values)
	for _, pair := range strings.Split(r.Header.Get("Authorization"), "&") {
		key, value, ok := strings.Cut(pair, "=")
		if !ok || auth.Has(key) {
			return false
		}
		auth.Set(key, value)
	}
	window := auth.Get("q-sign-time")
	start, end, found := strings.Cut(window, ";")
	first, firstErr := strconv.ParseInt(start, 10, 64)
	last, lastErr := strconv.ParseInt(end, 10, 64)
	now := time.Now().Unix()
	if !found || firstErr != nil || lastErr != nil || first > now || now >= last || last-first > 310 ||
		auth.Get("q-ak") != fixtureLaunchKey || auth.Get("q-key-time") != window ||
		auth.Get("q-sign-algorithm") != "sha1" || r.Header.Get("X-Cos-Security-Token") != fixtureLaunchSession ||
		auth.Get("q-header-list") != "host;x-cos-security-token" {
		return false
	}
	hash := sha1.Sum([]byte(strings.ToLower(r.Method) + "\n" + r.URL.Path + "\n" + r.URL.Query().Encode() + "\nhost=" + r.Host + "&x-cos-security-token=" + url.QueryEscape(fixtureLaunchSession) + "\n"))
	key := []byte(hex.EncodeToString(fixtureBucketMAC(sha1.New, []byte(fixtureLaunchSecret), window)))
	want := hex.EncodeToString(fixtureBucketMAC(sha1.New, key, "sha1\n"+window+"\n"+hex.EncodeToString(hash[:])+"\n"))
	return auth.Get("q-url-param-list") == queryNames && hmac.Equal([]byte(want), []byte(auth.Get("q-signature")))
}

func validFixtureOSSBucketSignature(r *http.Request, region string) bool {
	return validFixtureOSSSignature(r, region, "/")
}

func validFixtureOSSSignature(r *http.Request, region, resource string) bool {
	stamp := r.Header.Get("X-Oss-Date")
	date, err := time.Parse("20060102T150405Z", stamp)
	if err != nil || time.Since(date).Abs() > time.Minute || r.Header.Get("X-Oss-Content-Sha256") != "UNSIGNED-PAYLOAD" ||
		r.Header.Get("X-Oss-Security-Token") != fixtureLaunchSession {
		return false
	}
	var content string
	if value := r.Header.Get("Content-Type"); value != "" {
		content = "content-type:" + value + "\n"
	}
	signed := r.Method + "\n" + resource + "\n" + r.URL.RawQuery + "\n" + content + "host:" + r.Host + "\nx-oss-content-sha256:UNSIGNED-PAYLOAD\nx-oss-date:" +
		stamp + "\nx-oss-security-token:" + fixtureLaunchSession + "\n\nhost\nUNSIGNED-PAYLOAD"
	hash := sha256.Sum256([]byte(signed))
	scope := date.Format("20060102") + "/" + region + "/oss/aliyun_v4_request"
	key := []byte("aliyun_v4" + fixtureLaunchSecret)
	for _, component := range strings.Split(scope, "/") {
		key = fixtureBucketMAC(sha256.New, key, component)
	}
	signature := hex.EncodeToString(fixtureBucketMAC(sha256.New, key, "OSS4-HMAC-SHA256\n"+stamp+"\n"+scope+"\n"+hex.EncodeToString(hash[:])))
	want := "OSS4-HMAC-SHA256 Credential=" + fixtureLaunchKey + "/" + scope + ",AdditionalHeaders=host,Signature=" + signature
	return hmac.Equal([]byte(want), []byte(r.Header.Get("Authorization")))
}

func validFixtureOBSBucketSignature(r *http.Request) bool {
	return r.Header.Get("X-Obs-Bucket-Type") == "OBJECT" && validFixtureOBSSignature(r, "/", "x-obs-bucket-type:OBJECT\n")
}

func validFixtureOBSSignature(r *http.Request, resource, headers string) bool {
	date := r.Header.Get("Date")
	stamp, err := http.ParseTime(date)
	if err != nil || time.Since(stamp).Abs() > time.Minute || r.Header.Get("X-Auth-Token") != "" ||
		r.Header.Get("X-Obs-Security-Token") != fixtureOBSToken {
		return false
	}
	signed := r.Method + "\n\n" + r.Header.Get("Content-Type") + "\n" + date + "\n" + headers + "x-obs-security-token:" + fixtureOBSToken + "\n" + resource
	want := "OBS " + fixtureOBSAccess + ":" + base64.StdEncoding.EncodeToString(fixtureBucketMAC(sha1.New, []byte(fixtureOBSSecret), signed))
	return hmac.Equal([]byte(want), []byte(r.Header.Get("Authorization")))
}

func (f *bucketFixture) serveBucketSetting(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	query := r.URL.RawQuery
	name, _, _ := strings.Cut(r.Host, ".")
	var write func(http.ResponseWriter, *http.Request)
	if r.Method == http.MethodPut {
		switch query {
		case "versioning":
			write = f.putVersioning
		case "encryption":
			write = f.putEncryption
		case "publicAccessBlock":
			write = f.putPublicAccessBlock
		}
	}
	valid := slices.Contains(f.settingNames(), name) && (r.Method == http.MethodGet || write != nil) && r.URL.Path == "/" &&
		(query == "versioning" || query == "encryption" || query == "acl" || query == "publicAccessBlock" || query == "replication" || query == "lifecycle" || query == "object-lock" || query == "worm" || query == "objectWorm")
	switch f.vendor {
	case provider.TencentCVM:
		valid = valid && r.Host == name+".cos."+f.location+".myqcloud.com" && validFixtureCOSSignature(r, query)
	case provider.AlibabaECS:
		valid = valid && r.Host == name+".oss-"+f.location+".aliyuncs.com" && validFixtureOSSSignature(r, f.location, "/"+name+"/")
	case provider.HuaweiECS:
		valid = valid && r.Host == name+".obs."+f.location+".myhuaweicloud.com" && r.Header.Get("X-Obs-Bucket-Type") == "" &&
			validFixtureOBSSignature(r, "/"+name+"/?"+query, "")
	}
	if !valid {
		t.Error("bucket setting host, method or signature was invalid")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if write != nil {
		write(w, r)
		return
	}
	if f.settingFault != nil && f.settingFault(w, r, name) {
		return
	}
	w.Header().Set("Content-Type", "application/xml")
	if query == "object-lock" || query == "worm" || query == "objectWorm" {
		f.serveBucketRetention(t, w, name, query)
		return
	}
	if query == "lifecycle" {
		f.serveBucketLifecycle(t, w, name)
		return
	}
	if query == "replication" {
		f.serveBucketReplication(t, w)
		return
	}
	if query == "encryption" {
		f.serveBucketEncryption(t, w)
		return
	}
	if query == "acl" || query == "publicAccessBlock" {
		t.Error("unexpected bucket access setting read")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	const enabled = "<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>"
	body := enabled
	switch f.versionMode.Load() {
	case 1:
		w.WriteHeader(http.StatusTooManyRequests)
		return
	case 2:
		body = "<VersioningConfiguration/>"
		if f.vendor == provider.HuaweiECS {
			body = ""
		}
	case 3:
		body = "<VersioningConfiguration><Status>Suspended</Status></VersioningConfiguration>"
	case 4:
		body = "<VersioningConfiguration><Status>Enabled</Status><Status>Suspended</Status></VersioningConfiguration>"
	case 5:
		f.recreated.Store(true)
	}
	if _, err := io.WriteString(w, body); err != nil {
		t.Error(err)
	}
}

const fixtureBucketKeyID = "fixture-redacted-kms-key-id"

func (f *bucketFixture) serveBucketEncryption(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	mode := f.encryptionMode.Load()
	errorStatus, errorCode := http.StatusNotFound, "NoSuchEncryptionConfiguration"
	if f.vendor == provider.AlibabaECS {
		errorStatus, errorCode = http.StatusBadRequest, "NoSuchServerSideEncryptionRule"
	}
	switch mode {
	case 1:
		errorStatus = http.StatusForbidden
	case 3:
		errorCode = "NoSuchBucket"
	case 4:
		errorStatus = http.StatusTooManyRequests
	case 5:
		f.recreated.Store(true)
	case 9:
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if mode >= 1 && mode <= 4 {
		w.WriteHeader(errorStatus)
		if _, err := fmt.Fprintf(w, "<Error><Code>%s</Code><Message>%s</Message></Error>", errorCode, fixtureBucketKeyID); err != nil {
			t.Error(err)
		}
		return
	}
	algorithm := "KMS"
	if f.vendor == provider.HuaweiECS {
		algorithm = "kms"
	}
	if mode == 6 {
		algorithm = "AES256"
	}
	if mode == 7 {
		algorithm = "SM4"
	}
	encryption := "<SSEAlgorithm>" + algorithm + "</SSEAlgorithm>"
	if mode == 8 {
		encryption += encryption
	}
	details := "<KMSMasterKeyID>" + fixtureBucketKeyID + "</KMSMasterKeyID><ProjectID>discarded-project</ProjectID>"
	if f.putEncryption != nil && mode == 6 {
		details = ""
	}
	rule := "<ApplyServerSideEncryptionByDefault>" + encryption + details + "</ApplyServerSideEncryptionByDefault>"
	body := "<ServerSideEncryptionRule>" + rule + "</ServerSideEncryptionRule>"
	if f.vendor != provider.AlibabaECS {
		body = "<ServerSideEncryptionConfiguration><Rule>" + rule + "<BucketKeyEnabled>true</BucketKeyEnabled></Rule></ServerSideEncryptionConfiguration>"
	}
	if _, err := io.WriteString(w, body); err != nil {
		t.Error(err)
	}
}
