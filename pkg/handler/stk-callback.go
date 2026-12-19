package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/silaselisha/pokea/pkg/internal/builder"
)

// ErrInvalidCallback is returned, wrapped, when a body is not an STK push callback.
var ErrInvalidCallback = errors.New("pokea: invalid stk callback")

// STKCallback is the result M-Pesa posts to an STK push's callback URL.
//
// M-Pesa does not sign callbacks, so anyone who learns the URL can post one. Before you act on
// a payment, confirm it with STKQueryCtx using CheckoutRequestID.
type STKCallback struct {
	MerchantRequestID string
	CheckoutRequestID string
	// ResultCode is 0 when the customer paid. See STKQueryResult for common failures.
	ResultCode int
	ResultDesc string

	// Set when the customer paid.
	Amount             float64   // shillings
	MpesaReceiptNumber string    // e.g. NLJ7RT61SV
	TransactionDate    time.Time // East Africa Time
	PhoneNumber        string    // 2547XXXXXXXX
}

// Paid reports whether the customer completed the payment.
func (c *STKCallback) Paid() bool { return c != nil && c.ResultCode == 0 }

// ParseSTKCallback decodes the body M-Pesa posts to an STK push's callback URL.
func ParseSTKCallback(body []byte) (*STKCallback, error) {
	var env struct {
		Body struct {
			Callback *struct {
				MerchantRequestID string
				CheckoutRequestID string
				ResultCode        flexString
				ResultDesc        string
				CallbackMetadata  struct {
					Item []struct {
						Name  string
						Value flexString
					}
				}
			} `json:"stkCallback"`
		}
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCallback, err)
	}
	cb := env.Body.Callback
	if cb == nil || cb.CheckoutRequestID == "" {
		return nil, fmt.Errorf("%w: no stkCallback with a CheckoutRequestID", ErrInvalidCallback)
	}
	code, err := strconv.Atoi(string(cb.ResultCode))
	if err != nil {
		return nil, fmt.Errorf("%w: result code %q", ErrInvalidCallback, cb.ResultCode)
	}
	out := &STKCallback{
		MerchantRequestID: cb.MerchantRequestID,
		CheckoutRequestID: cb.CheckoutRequestID,
		ResultCode:        code,
		ResultDesc:        cb.ResultDesc,
	}
	for _, it := range cb.CallbackMetadata.Item {
		v := string(it.Value)
		switch it.Name {
		case "Amount":
			if out.Amount, err = strconv.ParseFloat(v, 64); err != nil {
				return nil, fmt.Errorf("%w: amount %q", ErrInvalidCallback, v)
			}
		case "MpesaReceiptNumber":
			out.MpesaReceiptNumber = v
		case "TransactionDate":
			if v != "" {
				if out.TransactionDate, err = time.ParseInLocation("20060102150405", v, builder.EAT); err != nil {
					return nil, fmt.Errorf("%w: transaction date %q", ErrInvalidCallback, v)
				}
			}
		case "PhoneNumber":
			out.PhoneNumber = v
		}
	}
	return out, nil
}
