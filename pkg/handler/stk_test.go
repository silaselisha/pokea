package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/silaselisha/pokea/pkg/internal/builder"
	"github.com/silaselisha/pokea/pkg/internal/config"
	"github.com/stretchr/testify/require"
)

// fakeMpesa answers token requests itself and passes every other request to api.
type fakeMpesa struct {
	mu       sync.Mutex
	tokens   int      // tokens issued
	tokenTTL string   // expires_in for issued tokens
	seen     []string // Authorization headers of API requests
	bodies   []map[string]any
	api      func(n int, r *http.Request) (int, string)
}

func (f *fakeMpesa) client() *http.Client {
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		reply := func(status int, body string) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}, nil
		}
		if strings.HasPrefix(r.URL.Path, "/oauth/") {
			f.tokens++
			ttl := f.tokenTTL
			if ttl == "" {
				ttl = "3599"
			}
			return reply(http.StatusOK, `{"access_token":"tok-`+string(rune('0'+f.tokens))+`","expires_in":"`+ttl+`"}`)
		}
		f.seen = append(f.seen, r.Header.Get("Authorization"))
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.bodies = append(f.bodies, body)
		return reply(f.api(len(f.seen), r))
	})}
}

func testConfig() *config.Configs {
	return &config.Configs{
		MpesaEnvironment:       "sandbox",
		PokeaConsumerKey:       "key",
		PokeaConsumerSecret:    "secret",
		PokeaBusinessShortCode: "174379",
		PokeaPassKey:           "passkey",
		PokeaTransactionType:   PayBillOnline,
		PokeaCallBackURL:       "https://example.com/default",
		PokeaAccountRef:        "Default",
	}
}

func newTestClient(t *testing.T, f *fakeMpesa, cfg *config.Configs) *PokeaClient {
	t.Helper()
	cl, err := NewClient(WithConfig(*cfg), WithHTTPClient(f.client()))
	require.NoError(t, err)
	return cl
}

const accepted = `{"MerchantRequestID":"29115-34620561-1","CheckoutRequestID":"ws_CO_191220191020363925","ResponseCode":"0","ResponseDescription":"Success. Request accepted for processing","CustomerMessage":"Success. Request accepted for processing"}`

func TestSTKPushRequest(t *testing.T) {
	f := &fakeMpesa{api: func(int, *http.Request) (int, string) { return http.StatusOK, accepted }}
	cl := newTestClient(t, f, testConfig())

	res, err := cl.STKPushCtx(context.Background(), STKPushRequest{
		PhoneNumber: "+254 712 345 678", Amount: 1500, AccountReference: "WO-7KQ2MX", Description: "Wayo shop",
		CallbackURL: "https://example.com/stk",
	})
	require.NoError(t, err)
	require.Equal(t, "ws_CO_191220191020363925", res.CheckoutRequestID)
	require.Equal(t, "29115-34620561-1", res.MerchantRequestID)

	b := f.bodies[0]
	require.Equal(t, "254712345678", b["PartyA"])
	require.Equal(t, "254712345678", b["PhoneNumber"])
	require.Equal(t, "174379", b["PartyB"])
	require.Equal(t, PayBillOnline, b["TransactionType"])
	require.Equal(t, "WO-7KQ2MX", b["AccountReference"])
	require.Equal(t, "https://example.com/stk", b["CallBackURL"])
	require.Equal(t, float64(1500), b["Amount"])
	ts := b["Timestamp"].(string)
	require.Equal(t, base64.StdEncoding.EncodeToString([]byte("174379passkey"+ts)), b["Password"])
	require.Equal(t, "Bearer tok-1", f.seen[0])
}

func TestSTKPushTillAndDefaults(t *testing.T) {
	f := &fakeMpesa{api: func(int, *http.Request) (int, string) { return http.StatusOK, accepted }}
	cl := newTestClient(t, f, testConfig())

	_, err := cl.STKPushCtx(context.Background(), STKPushRequest{PhoneNumber: "0112345678", Amount: 10, TransactionType: BuyGoodsOnline, PartyB: "5123456"})
	require.NoError(t, err)
	b := f.bodies[0]
	require.Equal(t, BuyGoodsOnline, b["TransactionType"])
	require.Equal(t, "5123456", b["PartyB"])
	require.Equal(t, "174379", b["BusinessShortCode"])
	require.Equal(t, "Default", b["AccountReference"])
	require.Equal(t, "https://example.com/default", b["CallBackURL"])

	// NIPush keeps working and uses the configuration.
	_, err = cl.NIPush("test", "0712345678", 1)
	require.NoError(t, err)
	require.Equal(t, "174379", f.bodies[1]["PartyB"])
}

func TestSTKPushValidation(t *testing.T) {
	f := &fakeMpesa{api: func(int, *http.Request) (int, string) { return http.StatusOK, accepted }}
	cl := newTestClient(t, f, testConfig())
	for _, req := range []STKPushRequest{
		{PhoneNumber: "0712345678", Amount: 0},
		{PhoneNumber: "0712345678", Amount: 10.5},
		{PhoneNumber: "+447700900123", Amount: 10},
		{PhoneNumber: "071234567", Amount: 10},
	} {
		_, err := cl.STKPushCtx(context.Background(), req)
		require.ErrorIs(t, err, ErrInvalidRequest, "%+v", req)
	}
	require.Empty(t, f.bodies, "nothing is sent when validation fails")

	_, err := (&PokeaClient{}).STKPushCtx(context.Background(), STKPushRequest{PhoneNumber: "0712345678", Amount: 1})
	require.ErrorIs(t, err, ErrNoConfig)
}

func TestTokenIsCachedAndRenewed(t *testing.T) {
	f := &fakeMpesa{api: func(int, *http.Request) (int, string) { return http.StatusOK, accepted }}
	cl := newTestClient(t, f, testConfig())
	ctx := context.Background()
	req := STKPushRequest{PhoneNumber: "0712345678", Amount: 1}

	_, err := cl.STKPushCtx(ctx, req)
	require.NoError(t, err)
	_, err = cl.STKPushCtx(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 1, f.tokens, "a fresh token is reused")

	// Within a minute of expiry the token is renewed before the request goes out.
	cl.mu.Lock()
	cl.expiresAt = time.Now().Add(30 * time.Second)
	cl.mu.Unlock()
	_, err = cl.STKPushCtx(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 2, f.tokens)
	require.Equal(t, "Bearer tok-2", f.seen[2])
}

func TestRejectedTokenIsReplacedOnce(t *testing.T) {
	f := &fakeMpesa{api: func(n int, _ *http.Request) (int, string) {
		if n == 1 {
			return http.StatusUnauthorized, `{"requestId":"r1","errorCode":"404.001.03","errorMessage":"Invalid Access Token"}`
		}
		return http.StatusOK, accepted
	}}
	cl := newTestClient(t, f, testConfig())

	res, err := cl.STKPushCtx(context.Background(), STKPushRequest{PhoneNumber: "0712345678", Amount: 1})
	require.NoError(t, err)
	require.Equal(t, "ws_CO_191220191020363925", res.CheckoutRequestID)
	require.Equal(t, []string{"Bearer tok-1", "Bearer tok-2"}, f.seen)

	// A second refusal is returned, not retried forever.
	f.api = func(int, *http.Request) (int, string) {
		return http.StatusUnauthorized, `{"requestId":"r2","errorCode":"404.001.03","errorMessage":"Invalid Access Token"}`
	}
	_, err = cl.STKPushCtx(context.Background(), STKPushRequest{PhoneNumber: "0712345678", Amount: 1})
	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr))
	require.Equal(t, "404.001.03", apiErr.Code)
	require.Len(t, f.seen, 4)
}

func TestSTKQuery(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		paid    bool
		code    string
		pending bool
		failed  bool
	}{
		{name: "paid", status: 200, paid: true, code: "0",
			body: `{"ResponseCode":"0","ResponseDescription":"The service request has been accepted successsfully","MerchantRequestID":"22205-34066-1","CheckoutRequestID":"ws_CO_1","ResultCode":"0","ResultDesc":"The service request is processed successfully."}`},
		{name: "numeric codes", status: 200, paid: true, code: "0",
			body: `{"ResponseCode":0,"CheckoutRequestID":"ws_CO_1","ResultCode":0,"ResultDesc":"ok"}`},
		{name: "cancelled", status: 200, code: "1032",
			body: `{"ResponseCode":"0","CheckoutRequestID":"ws_CO_1","ResultCode":"1032","ResultDesc":"Request cancelled by user"}`},
		{name: "still waiting", status: 500, pending: true,
			body: `{"requestId":"r","errorCode":"500.001.1001","errorMessage":"The transaction is being processed"}`},
		{name: "other error", status: 400, failed: true,
			body: `{"requestId":"r","errorCode":"400.002.02","errorMessage":"Bad Request - Invalid CheckoutRequestID"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeMpesa{api: func(int, *http.Request) (int, string) { return tc.status, tc.body }}
			cl := newTestClient(t, f, testConfig())
			res, err := cl.STKQueryCtx(context.Background(), "ws_CO_1")
			require.Equal(t, "ws_CO_1", f.bodies[0]["CheckoutRequestID"])
			require.Equal(t, "174379", f.bodies[0]["BusinessShortCode"])
			switch {
			case tc.pending:
				require.True(t, IsSTKPending(err))
			case tc.failed:
				require.Error(t, err)
				require.False(t, IsSTKPending(err))
			default:
				require.NoError(t, err)
				require.Equal(t, tc.paid, res.Paid())
				require.Equal(t, tc.code, res.ResultCode)
			}
		})
	}

	_, err := (&PokeaClient{configs: testConfig()}).STKQueryCtx(context.Background(), " ")
	require.ErrorIs(t, err, ErrInvalidRequest)
}

func TestParseSTKCallback(t *testing.T) {
	paid := `{"Body":{"stkCallback":{"MerchantRequestID":"29115-34620561-1","CheckoutRequestID":"ws_CO_191220191020363925","ResultCode":0,"ResultDesc":"The service request is processed successfully.","CallbackMetadata":{"Item":[{"Name":"Amount","Value":1.00},{"Name":"MpesaReceiptNumber","Value":"NLJ7RT61SV"},{"Name":"Balance"},{"Name":"TransactionDate","Value":20191219102115},{"Name":"PhoneNumber","Value":254708374149}]}}}}`
	cb, err := ParseSTKCallback([]byte(paid))
	require.NoError(t, err)
	require.True(t, cb.Paid())
	require.Equal(t, "ws_CO_191220191020363925", cb.CheckoutRequestID)
	require.Equal(t, 1.0, cb.Amount)
	require.Equal(t, "NLJ7RT61SV", cb.MpesaReceiptNumber)
	require.Equal(t, "254708374149", cb.PhoneNumber)
	require.True(t, cb.TransactionDate.Equal(time.Date(2019, 12, 19, 10, 21, 15, 0, builder.EAT)))

	cancelled := `{"Body":{"stkCallback":{"MerchantRequestID":"8555-67195-1","CheckoutRequestID":"ws_CO_27072017151044001","ResultCode":1032,"ResultDesc":"[STK_CB - ]Request cancelled by user"}}}`
	cb, err = ParseSTKCallback([]byte(cancelled))
	require.NoError(t, err)
	require.False(t, cb.Paid())
	require.Equal(t, 1032, cb.ResultCode)
	require.Empty(t, cb.MpesaReceiptNumber)

	for _, bad := range []string{`not json`, `{}`, `{"Body":{"stkCallback":{"ResultCode":0}}}`, `{"Body":{"stkCallback":{"CheckoutRequestID":"x","ResultCode":"zero"}}}`} {
		_, err := ParseSTKCallback([]byte(bad))
		require.ErrorIs(t, err, ErrInvalidCallback, bad)
	}
}
