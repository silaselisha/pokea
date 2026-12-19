package handler

import (
    "context"
)

type NICallbackParams struct {
	MerchantRequestID   string `json:"MerchantRequestID"`
	CheckoutRequestID   string `json:"CheckoutRequestID"`
	ResponseCode        string `json:"ResponseCode"`
	ResponseDescription string `json:"ResponseDescription"`
	CustomerMessage     string `json:"CustomerMessage"`
}

type ExpressReqParams struct {
	BusinessShortCode string
	Password          string
	Timestamp         string
	TransactionType   string
	Amount            float64
	PartyA            string
	PartyB            string
	PhoneNumber       string
	CallBackURL       string
	AccountReference  string
	TransactionDesc   string
}

// NIPush sends an STK push with the account reference, callback URL and transaction type from
// the configuration. Use STKPushCtx to set them per payment.
func (cl *PokeaClient) NIPush(description string, phoneNumber string, amount float64) (*PokeaResParams, error) {
    return cl.NIPushCtx(context.Background(), description, phoneNumber, amount)
}

// NIPushCtx is NIPush with a context.
func (cl *PokeaClient) NIPushCtx(ctx context.Context, description string, phoneNumber string, amount float64) (*PokeaResParams, error) {
    return cl.STKPushCtx(ctx, STKPushRequest{PhoneNumber: phoneNumber, Amount: amount, Description: description})
}
