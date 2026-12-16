package paymentproviders

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"testing"
)

func TestAdyenVerifyCallbacksProcessesEveryNotificationItem(t *testing.T) {
	key := []byte("key")
	p := NewAdyen(AdyenConfig{APIKey: "k", MerchantAccount: "M", HMACKey: fmt.Sprintf("%x", key)})
	sign := func(item string) string {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(item))
		return base64.StdEncoding.EncodeToString(mac.Sum(nil))
	}
	first := "PSP1::M:ref-1:1234:EUR:AUTHORISATION:true"
	second := "PSP2::M:ref-2:2345:EUR:AUTHORISATION:true"
	body := []byte(fmt.Sprintf(`{"notificationItems":[
		{"NotificationRequestItem":{"pspReference":"PSP1","merchantAccountCode":"M","merchantReference":"ref-1","eventCode":"AUTHORISATION","success":"true","amount":{"value":1234,"currency":"EUR"},"additionalData":{"hmacSignature":%q}}},
		{"NotificationRequestItem":{"pspReference":"PSP2","merchantAccountCode":"M","merchantReference":"ref-2","eventCode":"AUTHORISATION","success":"true","amount":{"value":2345,"currency":"EUR"},"additionalData":{"hmacSignature":%q}}}
	]}`, sign(first), sign(second)))
	cbs, err := p.VerifyCallbacks(http.Header{}, body)
	if err != nil {
		t.Fatalf("VerifyCallbacks: %v", err)
	}
	if len(cbs) != 2 || cbs[0].ProviderPaymentID != "ref-1" || cbs[1].ProviderPaymentID != "ref-2" ||
		!cbs[0].Paid || !cbs[1].Paid || cbs[1].Amount != "23.45" {
		t.Fatalf("batch callbacks = %+v", cbs)
	}
	if p.CallbackAckBody() != "[accepted]" {
		t.Fatalf("Adyen ack = %q, want [accepted]", p.CallbackAckBody())
	}
	alipay := NewAlipay(AlipayConfig{})
	if alipay.CallbackAckBody() != "success" {
		t.Fatalf("Alipay ack = %q, want success", alipay.CallbackAckBody())
	}
}
