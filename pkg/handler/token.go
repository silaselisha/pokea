package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"
)

// tokenSkew renews the access token this long before it expires, so a request never leaves with
// a token that lapses on the way.
const tokenSkew = time.Minute

// invalidTokenCode is the M-Pesa API error for a token it no longer accepts.
const invalidTokenCode = "404.001.03"

// requestPayload is every request body sent through handlerHelperCtx.
type requestPayload interface {
	B2BReqParams | B2CReqParams | C2BReqParams | ExpressReqParams | BExpressCheckoutParams
}

// expiry turns a token lifetime in seconds into a deadline. Safaricom issues tokens for an hour;
// a missing or unreadable lifetime is treated as one hour.
func expiry(now time.Time, expiresIn string) time.Time {
	secs, err := strconv.Atoi(expiresIn)
	if err != nil || secs <= 0 {
		secs = 3599
	}
	return now.Add(time.Duration(secs) * time.Second)
}

func (cl *PokeaClient) client() *http.Client {
	if cl.httpClient != nil {
		return cl.httpClient
	}
	return &http.Client{Timeout: 15 * time.Second}
}

// token returns an access token valid for at least tokenSkew, fetching a new one when the cached
// token is missing or about to expire. Safe for concurrent use: one caller refreshes while the
// others wait for its token.
func (cl *PokeaClient) token(ctx context.Context) (string, error) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if cl.configs == nil {
		// Built by hand rather than by NewClient: there is nothing to refresh with.
		return cl.AccessToken, nil
	}
	if cl.AccessToken != "" && time.Until(cl.expiresAt) > tokenSkew {
		return cl.AccessToken, nil
	}
	auth, err := ClientAuthWithClient(ctx, cl.configs, cl.client())
	if err != nil {
		return "", err
	}
	cl.AccessToken, cl.expiresAt = auth.AccessToken, expiry(time.Now(), auth.ExpiresIn)
	return cl.AccessToken, nil
}

// forgetToken drops tok so the next call fetches a new token. A token another caller has
// already replaced is left alone.
func (cl *PokeaClient) forgetToken(tok string) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if cl.AccessToken == tok {
		cl.expiresAt = time.Time{}
	}
}

// isInvalidToken reports whether the M-Pesa API refused the request's access token.
func isInvalidToken(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && (apiErr.Code == invalidTokenCode || apiErr.Status == http.StatusUnauthorized)
}

// tokenFailure reports a failed token fetch the way operations report their own failures.
func tokenFailure(err error) (*PokeaResParams, error) {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return failedResponse(apiErr)
	}
	return nil, err
}

// send posts body to url with a valid access token. When the M-Pesa API refuses the token
// (revoked, or expired early), it fetches a new one and tries once more.
func send[T requestPayload](cl *PokeaClient, ctx context.Context, body T, url string) (*PokeaResParams, error) {
	tok, err := cl.token(ctx)
	if err != nil {
		return tokenFailure(err)
	}
	res, err := handlerHelperCtx(cl, ctx, body, url, http.MethodPost, tok)
	if cl.configs == nil || !isInvalidToken(err) {
		return res, err
	}
	cl.forgetToken(tok)
	if tok, err = cl.token(ctx); err != nil {
		return tokenFailure(err)
	}
	return handlerHelperCtx(cl, ctx, body, url, http.MethodPost, tok)
}
