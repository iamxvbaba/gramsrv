package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"regexp"
	"strings"

	"go.uber.org/zap"
	"rsc.io/qr"

	"telesrv/internal/domain"
)

// PaymentProviderHandler is the public-web view of the payment-provider layer
// (app/paymentproviders). It exposes only what the hosted checkout page and the
// provider callbacks need.
type PaymentProviderHandler interface {
	PaymentIntentByToken(ctx context.Context, token string) (domain.PaymentIntent, bool, error)
	ConfirmWebhook(ctx context.Context, providerID string, header http.Header, body []byte) error
	ProviderIDs() []string
}

// maxPaymentWebhookBytes bounds an incoming provider callback body.
const maxPaymentWebhookBytes = 1 << 16

func (h *handler) paymentCheckout(w http.ResponseWriter, r *http.Request) {
	if h.payments == nil {
		http.NotFound(w, r)
		return
	}
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token == "" {
		http.NotFound(w, r)
		return
	}
	intent, found, err := h.payments.PaymentIntentByToken(r.Context(), token)
	if err != nil {
		h.logger.Warn("load payment intent failed", zap.Error(err))
		http.Error(w, "checkout unavailable", http.StatusInternalServerError)
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	page := providerCheckoutPage{
		AppName: h.appName,
		Token:   intent.Token,
		FormID:  fmt.Sprintf("%d", intent.FormID),
		Status:  string(intent.Status),
		PayURL:  intent.PayURL,
		// The value is a locally generated data: URI, so it is marked trusted;
		// html/template would otherwise blank a data: URL in src.
		QRDataURI: template.URL(qrDataURI(intent.QRPayload)),
		WalletURL: checkoutWalletURL(intent.QRPayload),
		Currency:  intent.DisplayCurrency,
		Amount:    formatMinorAmount(intent.DisplayAmount),
	}
	if account, raw, ok := nanoPaymentParts(intent.QRPayload); ok {
		page.WalletAccount, page.WalletRaw, page.WalletXNO = account, raw, nanoRawToXNO(raw)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := providerCheckoutTemplate.Execute(w, page); err != nil {
		h.logger.Warn("render provider checkout failed", zap.Error(err))
	}
}

func (h *handler) paymentStatus(w http.ResponseWriter, r *http.Request) {
	if h.payments == nil {
		http.NotFound(w, r)
		return
	}
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	intent, found, err := h.payments.PaymentIntentByToken(r.Context(), token)
	if err != nil {
		h.logger.Warn("load payment intent failed", zap.Error(err))
		http.Error(w, "status unavailable", http.StatusInternalServerError)
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status":  string(intent.Status),
		"pay_url": intent.PayURL,
	})
}

func (h *handler) paymentWebhook(w http.ResponseWriter, r *http.Request) {
	if h.payments == nil {
		http.NotFound(w, r)
		return
	}
	providerID := strings.TrimSpace(r.PathValue("provider"))
	if providerID == "" {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxPaymentWebhookBytes))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := h.payments.ConfirmWebhook(r.Context(), providerID, r.Header, body); err != nil {
		h.logger.Warn("payment webhook rejected", zap.String("provider", providerID), zap.Error(err))
		switch {
		case errors.Is(err, domain.ErrPaymentRateLimited):
			// Gateways retry on 429 instead of treating it as final.
			http.Error(w, "rate limited", http.StatusTooManyRequests)
		case errors.Is(err, domain.ErrPaymentUnavailable):
			// The gateway/node could not be re-read, so the callback is not
			// malformed: ask the sender to retry rather than rejecting it.
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		case errors.Is(err, domain.ErrPaymentUnknownProvider):
			http.Error(w, "unknown provider", http.StatusNotFound)
		default:
			http.Error(w, "rejected", http.StatusBadRequest)
		}
		return
	}
	ack := "ok"
	if acker, ok := h.payments.(interface{ WebhookAckBody(string) string }); ok {
		ack = acker.WebhookAckBody(providerID)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(ack))
}

// qrDataURI renders a payment string as a PNG QR-code data URI for the checkout
// page. An empty or unencodable payload yields an empty string.
func qrDataURI(payload string) string {
	payload = strings.TrimSpace(payload)
	if payload == "" {
		return ""
	}
	code, err := qr.Encode(payload, qr.M)
	if err != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(code.PNG())
}

// nanoPaymentString is the exact payment string the Nano provider builds: a
// nano_ account and a canonical raw amount, nothing else.
var nanoPaymentString = regexp.MustCompile(`^nano:(nano_[13][13456789abcdefghijkmnopqrstuwxyz]{59})\?amount=([1-9][0-9]{0,38})$`)

// nanoPaymentParts returns the account and the raw amount of a Nano payment
// string, and ok=false for any other payload.
func nanoPaymentParts(payload string) (account, raw string, ok bool) {
	m := nanoPaymentString.FindStringSubmatch(strings.TrimSpace(payload))
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// nanoRawToXNO writes a raw amount (10^30 raw = 1 XNO) as an exact XNO decimal.
func nanoRawToXNO(raw string) string {
	if len(raw) <= 30 {
		raw = strings.Repeat("0", 31-len(raw)) + raw
	}
	whole, frac := raw[:len(raw)-30], strings.TrimRight(raw[len(raw)-30:], "0")
	if frac == "" {
		return whole
	}
	return whole + "." + frac
}

// checkoutWalletURL returns the payment string as a link a wallet on the same
// device can open, for the Nano payment string only. That payment is matched on
// its exact raw amount, which only this string carries, and the checkout is
// usually opened on the phone that would have to scan the QR code. Any other
// payload stays QR-only; html/template would blank a nano: href unless it is
// marked trusted, so only this fixed shape is.
func checkoutWalletURL(payload string) template.URL {
	payload = strings.TrimSpace(payload)
	if !nanoPaymentString.MatchString(payload) {
		return ""
	}
	return template.URL(payload)
}

func formatMinorAmount(minor int64) string {
	if minor < 0 {
		minor = -minor
		return "-" + formatMinorAmount(minor)
	}
	return fmt.Sprintf("%d.%02d", minor/100, minor%100)
}

type providerCheckoutPage struct {
	AppName   string
	Token     string
	FormID    string
	Status    string
	PayURL    string
	QRDataURI template.URL
	WalletURL template.URL
	// The account and exact amount behind WalletURL, shown as text for a
	// payer whose browser does not hand the nano: link to a wallet.
	WalletAccount string
	WalletRaw     string
	WalletXNO     string
	Currency      string
	Amount        string
}

var providerCheckoutTemplate = template.Must(template.New("provider-checkout").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="referrer" content="no-referrer"><meta name="robots" content="noindex,nofollow">
<title>Payment · {{.AppName}}</title><style>
body{font:16px/1.5 system-ui,sans-serif;background:#f4f6f8;color:#17212b;margin:0;padding:24px}.card{max-width:520px;margin:9vh auto;background:#fff;border-radius:16px;padding:28px;box-shadow:0 8px 32px #0002}h1{margin-top:0}.note{color:#53606d}.status{min-height:24px;color:#b42318}.done{color:#18864b;font-weight:650}a.pay,button{display:block;box-sizing:border-box;width:100%;text-align:center;text-decoration:none;border:0;border-radius:10px;padding:13px 18px;background:#2481cc;color:#fff;font:inherit;font-weight:650;cursor:pointer}button:disabled{opacity:.55;cursor:default}.qr{text-align:center;margin:18px 0}.qr img{width:240px;height:240px;background:#fff;border:1px solid #e3e8ee;border-radius:12px}.copy{font-family:ui-monospace,monospace;word-break:break-all;user-select:all;-webkit-user-select:all}
</style></head><body><main class="card"><h1>Complete payment</h1>
<p class="note">Amount: {{.Amount}} {{.Currency}}</p>
{{if .PayURL}}<p><a class="pay" id="pay" href="{{.PayURL}}" target="_blank" rel="noopener noreferrer">Open payment page</a></p>{{end}}
{{if .QRDataURI}}<div class="qr"><img src="{{.QRDataURI}}" alt="Scan to pay" width="240" height="240"></div><p class="note">{{if .WalletURL}}Scan this QR code with a wallet on another device, or use the link or the details below on this one.{{else}}Scan this QR code with the payment app to complete the purchase.{{end}}</p>{{end}}
{{if .WalletURL}}<p><a class="pay" id="wallet" href="{{.WalletURL}}">Open in wallet</a></p><p class="note">If no wallet opens, send exactly this amount to this account:</p>
<p class="copy" id="wallet-account">{{.WalletAccount}}</p>
<p><span class="copy" id="wallet-xno">{{.WalletXNO}}</span> XNO = <span class="copy" id="wallet-raw">{{.WalletRaw}}</span> raw</p>
<p class="note">Pay the exact amount; a different amount is not matched to this order.</p>{{end}}
<p id="status" class="status" role="status">Waiting for payment confirmation…</p>
<button id="continue" type="button" disabled>Continue</button>
</main><script>
(() => {
  const token='{{.Token}}', formID='{{.FormID}}';
  // Resolve relative to the checkout path so the page still works when the
  // public web is mounted under a path prefix.
  const statusURL=location.pathname.replace(/\/checkout\/?$/,'/status')+'?token='+encodeURIComponent(token);
  const statusEl=document.getElementById('status'), continueBtn=document.getElementById('continue');
  let finished=false;
  function submit(){
    if(finished) return; finished=true;
    const proxy=window.TelegramWebviewProxy;
    if(!proxy||typeof proxy.postEvent!=='function'){statusEl.textContent='Open this checkout inside Telegram.';return;}
    proxy.postEvent('payment_form_submit', JSON.stringify({title:'payment', credentials:{type:'telesrv_provider', intent:token, form_id:formID}}));
  }
  function markPaid(){statusEl.textContent='Payment confirmed.';statusEl.className='done';continueBtn.disabled=false;submit();}
  continueBtn.addEventListener('click', submit);
  async function poll(){
    try{
      const res=await fetch(statusURL,{cache:'no-store'});
      if(res.ok){const data=await res.json();
        if(data.status==='paid'){markPaid();return;}
        if(data.status==='failed'||data.status==='expired'){statusEl.textContent='This payment is no longer available.';return;}
        if(data.pay_url&&!document.getElementById('pay')){const a=document.createElement('a');a.className='pay';a.id='pay';a.href=data.pay_url;a.target='_blank';a.rel='noopener noreferrer';a.textContent='Open payment page';statusEl.parentNode.insertBefore(a,statusEl);}
      }
    }catch(e){}
    setTimeout(poll,3000);
  }
  poll();
})();
</script></body></html>`))
