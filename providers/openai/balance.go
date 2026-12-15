package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/router"
)

// defaultQuotaPerUnit is the new-api quota units per USD used when
// GET /api/status does not report a positive quota_per_unit.
const defaultQuotaPerUnit = 500000

// balanceAdapter is the adapter of the kinds that report a balance or a
// credit through an API: deepseek, openrouter, and openai_compat (new-api or
// one-api gateways) (REQ-RTR-012). Other kinds use *Adapter, which is not a
// router.BalanceFetcher.
type balanceAdapter struct {
	*Adapter
}

// FetchBalance returns DeepSeek's account balance, OpenRouter's key credit,
// or a new-api gateway's account balance.
func (b balanceAdapter) FetchBalance(ctx context.Context) (router.LimitUpdate, error) {
	switch b.kind {
	case kindDeepSeek:
		return b.deepseekBalance(ctx)
	case kindOpenRouter:
		return b.openRouterCredit(ctx)
	case kindCompat:
		return b.newAPIBalance(ctx)
	}
	return router.LimitUpdate{}, router.ErrNotSupported
}

// newAPIBalance reads the account balance of a new-api or one-api gateway
// from GET <origin>/api/usage/token/ and converts it from quota units to USD
// with quota_per_unit from GET <origin>/api/status. The origin is the
// scheme://host of base_url: the provider key never leaves that host. A host
// without the endpoints returns router.ErrNotSupported.
func (a *Adapter) newAPIBalance(ctx context.Context) (router.LimitUpdate, error) {
	base, err := url.Parse(a.cfg.BaseURL)
	if err != nil {
		return router.LimitUpdate{}, err
	}
	origin := base.Scheme + "://" + base.Host
	data, err := a.get(ctx, origin+"/api/usage/token/")
	if err != nil {
		var pe *core.ProviderError
		if errors.As(err, &pe) && (pe.Status == http.StatusNotFound || pe.Status == http.StatusMethodNotAllowed) {
			return router.LimitUpdate{}, fmt.Errorf("new-api usage: %w", router.ErrNotSupported)
		}
		return router.LimitUpdate{}, err
	}
	var payload struct {
		Code bool `json:"code"`
		Data *struct {
			TotalAvailable flexNumber `json:"total_available"`
			UnlimitedQuota bool       `json:"unlimited_quota"`
			UserQuota      *struct {
				TotalAvailable flexNumber `json:"total_available"`
				TotalUsed      flexNumber `json:"total_used"`
			} `json:"user_quota"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return router.LimitUpdate{}, fmt.Errorf("new-api usage: %w: %v", router.ErrNotSupported, err)
	}
	if payload.Data == nil || !payload.Code {
		return router.LimitUpdate{}, fmt.Errorf("new-api usage: %w: no balance reported", router.ErrNotSupported)
	}
	available := payload.Data.TotalAvailable.value
	if payload.Data.UnlimitedQuota || payload.Data.UserQuota != nil {
		// unlimited_quota means the token itself has no limit; the user
		// quota is what is left when the gateway reports it.
		if payload.Data.UserQuota != nil {
			available = payload.Data.UserQuota.TotalAvailable.value
		}
	}
	if available < 0 {
		available = 0
	}
	return router.LimitUpdate{Balance: &router.Balance{
		Currency: "USD",
		Total:    available / a.newAPIQuotaPerUnit(ctx, origin),
	}}, nil
}

// newAPIQuotaPerUnit returns the quota units per USD, reading GET
// <origin>/api/status once and caching a positive value. A failed read or a
// missing or zero value falls back to defaultQuotaPerUnit without caching,
// so the next refresh retries.
func (a *Adapter) newAPIQuotaPerUnit(ctx context.Context, origin string) float64 {
	a.quotaMu.Lock()
	defer a.quotaMu.Unlock()
	if a.quotaPerUnit > 0 {
		return a.quotaPerUnit
	}
	data, err := a.get(ctx, origin+"/api/status")
	if err != nil {
		return defaultQuotaPerUnit
	}
	var payload struct {
		Data struct {
			QuotaPerUnit flexNumber `json:"quota_per_unit"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &payload); err != nil || payload.Data.QuotaPerUnit.value <= 0 {
		return defaultQuotaPerUnit
	}
	a.quotaPerUnit = payload.Data.QuotaPerUnit.value
	return a.quotaPerUnit
}

// deepseekBalance reads GET <scheme://host>/user/balance. With several
// currencies the USD entry wins, else the first.
func (a *Adapter) deepseekBalance(ctx context.Context) (router.LimitUpdate, error) {
	base, err := url.Parse(a.cfg.BaseURL)
	if err != nil {
		return router.LimitUpdate{}, err
	}
	endpoint := base.Scheme + "://" + base.Host + "/user/balance"
	data, err := a.get(ctx, endpoint)
	if err != nil {
		return router.LimitUpdate{}, err
	}
	var payload struct {
		BalanceInfos []struct {
			Currency        string     `json:"currency"`
			TotalBalance    flexNumber `json:"total_balance"`
			GrantedBalance  flexNumber `json:"granted_balance"`
			ToppedUpBalance flexNumber `json:"topped_up_balance"`
		} `json:"balance_infos"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return router.LimitUpdate{}, fmt.Errorf("deepseek balance: %w", err)
	}
	if len(payload.BalanceInfos) == 0 {
		return router.LimitUpdate{}, fmt.Errorf("deepseek balance: no balance reported")
	}
	pick := payload.BalanceInfos[0]
	for _, info := range payload.BalanceInfos {
		if strings.EqualFold(info.Currency, "USD") {
			pick = info
			break
		}
	}
	return router.LimitUpdate{Balance: &router.Balance{
		Currency: strings.ToUpper(pick.Currency),
		Total:    pick.TotalBalance.value,
		Granted:  pick.GrantedBalance.value,
		ToppedUp: pick.ToppedUpBalance.value,
	}}, nil
}

// openRouterCredit reads GET {base_url}/key for the key's limit, usage, and
// remaining. A key with a limit reports them from /key. A key without a limit
// reports the owner's account credit from GET {base_url}/credits instead:
// limit = total credits, used = total usage, remaining = total credits - total
// usage. When /credits fails or reports no total credit, it falls back to the
// key's usage with nil LimitUSD and RemainingUSD.
func (a *Adapter) openRouterCredit(ctx context.Context) (router.LimitUpdate, error) {
	data, err := a.get(ctx, strings.TrimRight(a.cfg.BaseURL, "/")+"/key")
	if err != nil {
		return router.LimitUpdate{}, err
	}
	var payload struct {
		Data struct {
			Limit          flexNumber `json:"limit"`
			Usage          flexNumber `json:"usage"`
			LimitRemaining flexNumber `json:"limit_remaining"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return router.LimitUpdate{}, fmt.Errorf("openrouter key: %w", err)
	}
	d := payload.Data
	credit := &router.Credit{UsedUSD: d.Usage.value}
	if d.Limit.set {
		limit := d.Limit.value
		remaining := max(limit-d.Usage.value, 0)
		if d.LimitRemaining.set {
			remaining = d.LimitRemaining.value
		}
		credit.LimitUSD = &limit
		credit.RemainingUSD = &remaining
		return router.LimitUpdate{Credit: credit}, nil
	}
	data, err = a.get(ctx, strings.TrimRight(a.cfg.BaseURL, "/")+"/credits")
	if err == nil {
		var account struct {
			Data struct {
				TotalCredits flexNumber `json:"total_credits"`
				TotalUsage   flexNumber `json:"total_usage"`
			} `json:"data"`
		}
		if json.Unmarshal(data, &account) == nil && account.Data.TotalCredits.set {
			total := account.Data.TotalCredits.value
			remaining := max(total-account.Data.TotalUsage.value, 0)
			return router.LimitUpdate{Credit: &router.Credit{
				LimitUSD:     &total,
				UsedUSD:      account.Data.TotalUsage.value,
				RemainingUSD: &remaining,
			}}, nil
		}
	}
	return router.LimitUpdate{Credit: credit}, nil
}
