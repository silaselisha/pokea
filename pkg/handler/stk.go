package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"

	"github.com/silaselisha/pokea/pkg/internal/builder"
	"github.com/silaselisha/pokea/pkg/internal/config"
)

// Transaction types for an STK push.
const (
	PayBillOnline  = "CustomerPayBillOnline"  // to a paybill number
	BuyGoodsOnline = "CustomerBuyGoodsOnline" // to a till number (Buy Goods)
)

// ErrInvalidRequest is returned, wrapped, when a request fails validation before it is sent.
var ErrInvalidRequest = errors.New("pokea: invalid request")

// ErrNoConfig is returned by operations on a client that was not built by NewClient.
var ErrNoConfig = errors.New("pokea: client has no configuration; build it with NewClient")

// STKPushRequest is one M-Pesa Express (STK push) payment prompt. Empty optional fields fall
// back to the client's configuration.
type STKPushRequest struct {
	// PhoneNumber receives the prompt: 07XXXXXXXX, 01XXXXXXXX, 2547XXXXXXXX, 2541XXXXXXXX or
	// +254 forms, with or without spaces.
	PhoneNumber string
	// Amount in whole shillings, at least 1. M-Pesa rejects fractions.
	Amount float64
	// AccountReference is shown to the customer and on statements, up to 12 characters. Use it
	// for your order or invoice number. Defaults to POKEA_ACCOUNT_REF.
	AccountReference string
	// Description is a note on the transaction, up to 13 characters.
	Description string
	// CallbackURL receives the result. Defaults to POKEA_CALL_BACK_URL.
	CallbackURL string
	// TransactionType is PayBillOnline or BuyGoodsOnline. Defaults to POKEA_TRANSACTION_TYPE.
	TransactionType string
	// PartyB receives the money: the paybill, or for Buy Goods the till number, which differs
	// from the store number in POKEA_BUSINESS_SHORT_CODE. Defaults to POKEA_PARTY_B, then to the
	// business short code.
	PartyB string
}

func firstSet(vals ...string) string {
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

// stkPassword is the base64 of the short code, the passkey and the timestamp.
func stkPassword(cfg *config.Configs, timestamp string) string {
	return base64.StdEncoding.EncodeToString([]byte(cfg.PokeaBusinessShortCode + cfg.PokeaPassKey + timestamp))
}

// STKPushCtx sends a payment prompt to the customer's phone. A nil error means M-Pesa accepted
// the request, not that the customer paid: keep res.CheckoutRequestID, then wait for the
// callback (ParseSTKCallback) or ask with STKQueryCtx.
func (cl *PokeaClient) STKPushCtx(ctx context.Context, req STKPushRequest) (*PokeaResParams, error) {
	cfg := cl.configs
	if cfg == nil {
		return nil, ErrNoConfig
	}
	phone, err := builder.PhoneNumberFormatter(req.PhoneNumber)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRequest, err)
	}
	if req.Amount < 1 || req.Amount != math.Trunc(req.Amount) {
		return nil, fmt.Errorf("%w: amount must be whole shillings, at least 1", ErrInvalidRequest)
	}
	timestamp := builder.GenTimestamp()
	payload := ExpressReqParams{
		BusinessShortCode: cfg.PokeaBusinessShortCode,
		Password:          stkPassword(cfg, timestamp),
		Timestamp:         timestamp,
		TransactionType:   firstSet(req.TransactionType, cfg.PokeaTransactionType, PayBillOnline),
		Amount:            req.Amount,
		PartyA:            phone,
		PartyB:            firstSet(req.PartyB, cfg.PokeaPartyB, cfg.PokeaBusinessShortCode),
		PhoneNumber:       phone,
		CallBackURL:       firstSet(req.CallbackURL, cfg.PokeaCallBackURL),
		AccountReference:  firstSet(req.AccountReference, cfg.PokeaAccountRef),
		TransactionDesc:   req.Description,
	}
	url := builder.BaseUrlBuilder(cfg.MpesaEnvironment) + "/mpesa/stkpush/v1/processrequest"
	return send(cl, ctx, payload, url)
}

// STKQueryResult is M-Pesa's answer about one STK push.
type STKQueryResult struct {
	ResponseCode        string
	ResponseDescription string
	MerchantRequestID   string
	CheckoutRequestID   string
	// ResultCode is "0" when the customer paid. Common failures: "1032" cancelled by the
	// customer, "1037" the phone could not be reached, "1" not enough money, "2001" wrong PIN.
	ResultCode string
	ResultDesc string
}

// Paid reports whether the customer completed the payment.
func (r *STKQueryResult) Paid() bool { return r != nil && r.ResultCode == "0" }

type stkQueryParams struct {
	BusinessShortCode string
	Password          string
	Timestamp         string
	CheckoutRequestID string
}

// flexString decodes a JSON string or number as a string: M-Pesa sends codes both ways.
type flexString string

func (s *flexString) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	if len(b) > 0 && b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*s = flexString(v)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*s = flexString(n.String())
	return nil
}

// pendingCode and pendingMessage are what the query returns while the customer has not answered.
const (
	pendingCode    = "500.001.1001"
	pendingMessage = "being processed"
)

// IsSTKPending reports whether err from STKQueryCtx means there is no result yet: the prompt is
// still on the customer's phone. Ask again in a few seconds.
func IsSTKPending(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Code == pendingCode && strings.Contains(strings.ToLower(apiErr.Message), pendingMessage)
}

// STKQueryCtx asks M-Pesa for the result of an STK push. M-Pesa does not sign its callbacks, so
// confirm a payment with this before acting on a callback. While the customer has not answered,
// it returns an error for which IsSTKPending is true.
func (cl *PokeaClient) STKQueryCtx(ctx context.Context, checkoutRequestID string) (*STKQueryResult, error) {
	cfg := cl.configs
	if cfg == nil {
		return nil, ErrNoConfig
	}
	checkoutRequestID = strings.TrimSpace(checkoutRequestID)
	if checkoutRequestID == "" {
		return nil, fmt.Errorf("%w: checkout request ID is required", ErrInvalidRequest)
	}
	timestamp := builder.GenTimestamp()
	body := stkQueryParams{
		BusinessShortCode: cfg.PokeaBusinessShortCode,
		Password:          stkPassword(cfg, timestamp),
		Timestamp:         timestamp,
		CheckoutRequestID: checkoutRequestID,
	}
	url := builder.BaseUrlBuilder(cfg.MpesaEnvironment) + "/mpesa/stkpushquery/v1/query"
	tok, err := cl.token(ctx)
	if err != nil {
		return nil, err
	}
	res, err := cl.stkQuery(ctx, url, tok, body)
	if !isInvalidToken(err) {
		return res, err
	}
	cl.forgetToken(tok)
	if tok, err = cl.token(ctx); err != nil {
		return nil, err
	}
	return cl.stkQuery(ctx, url, tok, body)
}

func (cl *PokeaClient) stkQuery(ctx context.Context, url, tok string, body stkQueryParams) (*STKQueryResult, error) {
	const op = "pokea stk query"
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(buf))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := cl.client().Do(req)
	if err != nil {
		return nil, unreachableError(op, 0, nil, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, unreachableError(op, res.StatusCode, nil, err)
	}
	var out struct {
		ResponseCode        flexString
		ResponseDescription string
		MerchantRequestID   string
		CheckoutRequestID   string
		ResultCode          flexString
		ResultDesc          string
		PokeaErrorParams
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, unreachableError(op, res.StatusCode, raw, err)
	}
	if out.ErrorCode != "" || res.StatusCode < 200 || res.StatusCode > 299 {
		apiErr := &APIError{Status: res.StatusCode, Code: out.ErrorCode, Message: out.ErrorMessage, RequestID: out.RequestID, RawBody: raw, Op: op}
		if apiErr.Message == "" {
			apiErr.Message = http.StatusText(res.StatusCode)
		}
		return nil, apiErr
	}
	return &STKQueryResult{
		ResponseCode:        string(out.ResponseCode),
		ResponseDescription: out.ResponseDescription,
		MerchantRequestID:   out.MerchantRequestID,
		CheckoutRequestID:   out.CheckoutRequestID,
		ResultCode:          string(out.ResultCode),
		ResultDesc:          out.ResultDesc,
	}, nil
}
