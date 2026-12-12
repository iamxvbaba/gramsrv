package paymentproviders

// Provider factories. Each reads its TELESRV_PAYMENT_<NAME>_* settings and
// reports ok=false when the credentials it needs are absent, so
// TELESRV_PAYMENT_PROVIDERS can list every gateway safely and only the
// configured ones are built.

func rublesOr(s Settings, def string) string {
	return firstNonEmpty(s.get("currency"), def)
}

func init() {
	registerFactory("cryptobot", func(s Settings) (Provider, bool) {
		token := s.first("api_token", "token")
		if token == "" {
			return nil, false
		}
		return NewCryptoBot(CryptoBotConfig{
			Token: token, BaseURL: s.get("base_url"), Testnet: s.bool("testnet"),
			Assets: s.list("assets"), ExpiresHours: s.int("expires_hours", 24),
		}), true
	})
	registerFactory("heleket", func(s Settings) (Provider, bool) {
		merchant := s.first("merchant_id", "merchant")
		key := s.first("api_key", "key")
		if merchant == "" || key == "" {
			return nil, false
		}
		return NewHeleket(HeleketConfig{
			MerchantID: merchant, APIKey: key, BaseURL: s.get("base_url"),
			DefaultCurrency: s.first("default_currency", "to_currency"), Network: s.get("network"),
			LifetimeSeconds: s.int("lifetime_seconds", 3600),
		}), true
	})
	registerFactory("platega", func(s Settings) (Provider, bool) {
		merchant := s.first("merchant_id", "merchant")
		secret := s.first("secret", "secret_key")
		if merchant == "" || secret == "" {
			return nil, false
		}
		return NewPlatega(PlategaConfig{
			MerchantID: merchant, Secret: secret, BaseURL: s.get("base_url"),
			APIVersion: s.get("api_version"), Currency: s.get("currency"), Methods: s.intList("methods"),
		}), true
	})
	registerFactory("stripe", func(s Settings) (Provider, bool) {
		key := s.first("secret_key", "api_key")
		if key == "" {
			return nil, false
		}
		return NewStripe(StripeConfig{
			SecretKey: key, WebhookSecret: s.first("webhook_secret", "endpoint_secret"),
			BaseURL: s.get("base_url"), Currency: s.get("currency"),
		}), true
	})
	registerFactory("yookassa", func(s Settings) (Provider, bool) {
		shopID, secret := s.get("shop_id"), s.get("secret_key")
		if shopID == "" || secret == "" {
			return nil, false
		}
		return &YooKassa{shopID: shopID, secretKey: secret,
			baseURL:   firstNonEmpty(s.get("base_url"), "https://api.yookassa.ru/v3"),
			returnURL: s.get("return_url"), client: newHTTPClient()}, true
	})
	registerFactory("tribute", func(s Settings) (Provider, bool) {
		link, key := s.get("donate_link"), s.get("api_key")
		if link == "" || key == "" {
			return nil, false
		}
		return &Tribute{donateLink: link, apiKey: key}, true
	})
	registerFactory("mulenpay", func(s Settings) (Provider, bool) {
		apiKey, shopID, secret := s.get("api_key"), s.get("shop_id"), s.get("secret_key")
		if apiKey == "" || shopID == "" || secret == "" {
			return nil, false
		}
		return &MulenPay{apiKey: apiKey, shopID: shopID, secretKey: secret,
			baseURL: firstNonEmpty(s.get("base_url"), "https://mulenpay.ru/api"), client: newHTTPClient()}, true
	})
	registerFactory("pal24", func(s Settings) (Provider, bool) {
		token, shopID := s.get("api_token"), s.get("shop_id")
		if token == "" || shopID == "" {
			return nil, false
		}
		return &Pal24{apiToken: token, shopID: shopID,
			baseURL:        firstNonEmpty(s.get("base_url"), "https://pal24.pro/api/v1/"),
			signatureToken: s.get("signature_token"), client: newHTTPClient()}, true
	})
	registerFactory("wata", func(s Settings) (Provider, bool) {
		token, publicKey := s.get("access_token"), s.get("public_key")
		if token == "" || publicKey == "" {
			return nil, false
		}
		key, err := parseRSAPublicKeyPEM(publicKey)
		if err != nil {
			return nil, false
		}
		return &WATA{accessToken: token, publicKeyPEM: publicKey, publicKey: key,
			baseURL: firstNonEmpty(s.get("base_url"), "https://api.wata.pro/api/h2h"), client: newHTTPClient()}, true
	})
	registerFactory("cloudpayments", func(s Settings) (Provider, bool) {
		publicID, secret := s.get("public_id"), s.get("api_secret")
		if publicID == "" || secret == "" {
			return nil, false
		}
		return &CloudPayments{publicID: publicID, apiSecret: secret,
			baseURL:  firstNonEmpty(s.get("base_url"), "https://api.cloudpayments.ru"),
			currency: rublesOr(s, "RUB"), client: newHTTPClient()}, true
	})
	registerFactory("freekassa", func(s Settings) (Provider, bool) {
		shopID, apiKey, secret2 := s.get("shop_id"), s.get("api_key"), s.get("secret_word_2")
		if shopID == "" || apiKey == "" || secret2 == "" {
			return nil, false
		}
		return &Freekassa{shopID: shopID, apiKey: apiKey, secret2: secret2,
			baseURL: firstNonEmpty(s.get("base_url"), "https://api.fk.life/v1"), currency: rublesOr(s, "RUB"),
			paymentSystemID: s.get("payment_system_id"), email: s.get("email"), ip: s.get("ip"), client: newHTTPClient()}, true
	})
	registerFactory("kassa_ai", func(s Settings) (Provider, bool) {
		shopID, apiKey, secret2 := s.get("shop_id"), s.get("api_key"), s.get("secret_word_2")
		if shopID == "" || apiKey == "" || secret2 == "" {
			return nil, false
		}
		return &KassaAI{shopID: shopID, apiKey: apiKey, secret2: secret2,
			baseURL: firstNonEmpty(s.get("base_url"), "https://api.fk.life/v1"), currency: rublesOr(s, "RUB"),
			paymentSystemID: s.get("payment_system_id"), client: newHTTPClient()}, true
	})
	registerFactory("riopay", func(s Settings) (Provider, bool) {
		token := s.get("api_token")
		if token == "" {
			return nil, false
		}
		return &RioPay{apiToken: token, webhookSecret: s.get("webhook_secret"),
			baseURL: firstNonEmpty(s.get("base_url"), "https://api.riopay.online"), client: newHTTPClient()}, true
	})
	registerFactory("severpay", func(s Settings) (Provider, bool) {
		mid, token := s.get("mid"), s.get("token")
		if mid == "" || token == "" {
			return nil, false
		}
		return &SeverPay{mid: mid, token: token,
			baseURL:  firstNonEmpty(s.get("base_url"), "https://severpay.io/api/merchant"),
			currency: rublesOr(s, "RUB"), client: newHTTPClient()}, true
	})
	registerFactory("rollypay", func(s Settings) (Provider, bool) {
		apiKey, secret := s.get("api_key"), s.get("secret_key")
		if apiKey == "" || secret == "" {
			return nil, false
		}
		return &RollyPay{apiKey: apiKey, secretKey: secret,
			baseURL: firstNonEmpty(s.get("base_url"), "https://rollypay.io/api/v1"), client: newHTTPClient()}, true
	})
	registerFactory("overpay", func(s Settings) (Provider, bool) {
		username, password, projectID := s.get("username"), s.get("password"), s.get("project_id")
		if username == "" || password == "" || projectID == "" {
			return nil, false
		}
		return &Overpay{username: username, password: password, projectID: projectID,
			baseURL:  firstNonEmpty(s.get("base_url"), "https://api.overpay.io"),
			currency: rublesOr(s, "RUB"), client: newHTTPClient()}, true
	})
	registerFactory("aurapay", func(s Settings) (Provider, bool) {
		apiKey, shopID, secret := s.get("api_key"), s.get("shop_id"), s.get("secret_key")
		if apiKey == "" || shopID == "" || secret == "" {
			return nil, false
		}
		return &AuraPay{apiKey: apiKey, shopID: shopID, secretKey: secret,
			baseURL: firstNonEmpty(s.get("base_url"), "https://app.aurapay.tech"), client: newHTTPClient()}, true
	})
	registerFactory("etoplatezhi", func(s Settings) (Provider, bool) {
		projectID, secret := s.get("project_id"), s.get("secret_key")
		if projectID == "" || secret == "" {
			return nil, false
		}
		return &Etoplatezhi{projectID: projectID, secretKey: secret,
			baseURL:  firstNonEmpty(s.get("base_url"), "https://paymentpage.etoplatezhi.ru/payment"),
			currency: rublesOr(s, "RUB")}, true
	})
	registerFactory("antilopay", func(s Settings) (Provider, bool) {
		projectID, secretID := s.get("project_id"), s.get("secret_id")
		privateKey, publicKey := s.get("private_key"), s.get("public_key")
		if projectID == "" || secretID == "" || privateKey == "" || publicKey == "" {
			return nil, false
		}
		priv, err := rsaPrivateKeyFromSetting(privateKey)
		if err != nil {
			return nil, false
		}
		pub, err := rsaPublicKeyFromSetting(publicKey)
		if err != nil {
			return nil, false
		}
		return &Antilopay{projectID: projectID, secretID: secretID,
			privateKey: privateKey, publicKey: publicKey, priv: priv, pub: pub,
			currency:    rublesOr(s, "RUB"),
			baseURL:     firstNonEmpty(s.get("base_url"), "https://lk.antilopay.com"),
			productName: firstNonEmpty(s.get("product_name"), "Top-up"),
			productType: firstNonEmpty(s.get("product_type"), "services"), client: newHTTPClient()}, true
	})
	registerFactory("jupiter", func(s Settings) (Provider, bool) {
		token, secret := s.get("token"), s.get("secret")
		if token == "" || secret == "" {
			return nil, false
		}
		return &Jupiter{token: token, secret: secret,
			baseURL:  firstNonEmpty(s.get("base_url"), "https://app.juppiter.tech"),
			currency: rublesOr(s, "RUB"), methodID: s.get("method_id"),
			fallbackEmail: firstNonEmpty(s.get("fallback_email"), "user@example.com"),
			fallbackPhone: firstNonEmpty(s.get("fallback_phone"), "0000000000"),
			fallbackName:  firstNonEmpty(s.get("fallback_name"), "User"), client: newHTTPClient()}, true
	})
	registerFactory("cispay", func(s Settings) (Provider, bool) {
		shopID, apiKey := s.get("shop_id"), s.get("api_key")
		if shopID == "" || apiKey == "" {
			return nil, false
		}
		return &CisPay{shopID: shopID, apiKey: apiKey,
			baseURL: firstNonEmpty(s.get("base_url"), "https://api.cispay.app"), client: newHTTPClient()}, true
	})
	registerFactory("tabpay", func(s Settings) (Provider, bool) {
		apiKey, secret := s.get("api_key"), s.get("webhook_secret")
		if apiKey == "" || secret == "" {
			return nil, false
		}
		return &TabPay{apiKey: apiKey, webhookSecret: secret,
			baseURL: firstNonEmpty(s.get("base_url"), "https://tabpay.org/api"), client: newHTTPClient()}, true
	})
	registerFactory("anore", func(s Settings) (Provider, bool) {
		apiKey, secret := s.get("api_key"), s.get("secret_key")
		if apiKey == "" || secret == "" {
			return nil, false
		}
		return &Anore{apiKey: apiKey, secretKey: secret, shopID: s.get("shop_id"),
			baseURL: firstNonEmpty(s.get("api_url"), s.get("base_url"), "https://api.anore.cc/v1"), client: newHTTPClient()}, true
	})
	registerFactory("payhot", func(s Settings) (Provider, bool) {
		apiKey, secret := s.get("api_key"), s.get("webhook_secret")
		if apiKey == "" || secret == "" {
			return nil, false
		}
		return &PayHot{apiKey: apiKey, webhookSecret: secret, previousSecret: s.get("previous_webhook_secret"),
			baseURL: firstNonEmpty(s.get("base_url"), "https://app.pay.hot/api/v2"),
			method:  firstNonEmpty(s.get("method"), "sbp"), client: newHTTPClient()}, true
	})
	registerFactory("paritypay", func(s Settings) (Provider, bool) {
		shopID, secret, callbackSecret := s.get("shop_id"), s.get("secret_key"), s.get("callback_secret")
		if shopID == "" || secret == "" || callbackSecret == "" {
			return nil, false
		}
		return &ParityPay{shopID: shopID, secretKey: secret, callbackSecret: callbackSecret,
			baseURL: firstNonEmpty(s.get("base_url"), "https://api.paritypay.net"), client: newHTTPClient()}, true
	})
	registerFactory("donut", func(s Settings) (Provider, bool) {
		token, secret := s.get("token"), s.get("secret")
		if token == "" || secret == "" {
			return nil, false
		}
		return &Donut{token: token, secret: secret,
			baseURL:  firstNonEmpty(s.get("base_url"), "https://gw.donut.business"),
			currency: rublesOr(s, "RUB"), methodID: s.get("method_id"), client: newHTTPClient()}, true
	})
	registerFactory("lava", func(s Settings) (Provider, bool) {
		shopID, secret, webhookSecret := s.get("shop_id"), s.get("secret_key"), s.get("webhook_secret")
		if shopID == "" || secret == "" || webhookSecret == "" {
			return nil, false
		}
		return &Lava{shopID: shopID, secretKey: secret, webhookSecret: webhookSecret,
			baseURL:  firstNonEmpty(s.get("base_url"), "https://api.lava.ru"),
			currency: rublesOr(s, "RUB"), client: newHTTPClient()}, true
	})
	registerFactory("cashera", func(s Settings) (Provider, bool) {
		apiKey, apiSecret := s.get("api_key"), s.get("api_secret")
		if apiKey == "" || apiSecret == "" {
			return nil, false
		}
		return &Cashera{apiKey: apiKey, apiSecret: apiSecret,
			baseURL: firstNonEmpty(s.get("base_url"), "https://api.cashera.cash/api/v1"), client: newHTTPClient()}, true
	})
	registerFactory("2328", func(s Settings) (Provider, bool) {
		project, key := s.first("project_uuid", "project"), s.first("api_key", "key")
		if project == "" || key == "" {
			return nil, false
		}
		return New2328(Gateway2328Config{
			ProjectUUID: project, APIKey: key, BaseURL: s.get("base_url"),
			Currency: s.get("currency"), ToCurrency: s.first("to_currency", "default_currency"),
			Network: s.get("network"), TTLSeconds: s.int("ttl_seconds", 3600),
			UserAgent: s.get("user_agent"),
		}), true
	})
	registerFactory("paypal", func(s Settings) (Provider, bool) {
		clientID, secret := s.first("client_id", "client"), s.first("secret", "client_secret")
		webhook := s.get("webhook_id")
		if clientID == "" || secret == "" || webhook == "" {
			return nil, false
		}
		return NewPayPal(PayPalConfig{
			ClientID: clientID, Secret: secret, WebhookID: webhook,
			BaseURL: s.get("base_url"), Currency: s.get("currency"), BrandName: s.get("brand_name"),
		}), true
	})
	registerFactory("mollie", func(s Settings) (Provider, bool) {
		key := s.first("api_key", "key")
		if key == "" {
			return nil, false
		}
		return NewMollie(MollieConfig{APIKey: key, BaseURL: s.get("base_url"), Currency: s.get("currency")}), true
	})
	registerFactory("adyen", func(s Settings) (Provider, bool) {
		key, merchant, hmacKey := s.get("api_key"), s.get("merchant_account"), s.first("hmac_key", "hmac")
		if key == "" || merchant == "" || hmacKey == "" {
			return nil, false
		}
		return NewAdyen(AdyenConfig{
			APIKey: key, MerchantAccount: merchant, HMACKey: hmacKey,
			BaseURL: s.get("base_url"), Currency: s.get("currency"),
		}), true
	})
	registerFactory("checkoutcom", func(s Settings) (Provider, bool) {
		key := s.first("secret_key", "api_key")
		if key == "" {
			return nil, false
		}
		return NewCheckoutCom(CheckoutComConfig{
			SecretKey: key, SignatureKey: s.first("signature_key", "webhook_secret"),
			BaseURL: s.get("base_url"), Currency: s.get("currency"),
		}), true
	})
	registerFactory("square", func(s Settings) (Provider, bool) {
		token, location, sigKey, hook := s.get("access_token"), s.get("location_id"), s.get("signature_key"), s.get("webhook_url")
		if token == "" || location == "" || sigKey == "" || hook == "" {
			return nil, false
		}
		return NewSquare(SquareConfig{
			AccessToken: token, LocationID: location, SignatureKey: sigKey, WebhookURL: hook,
			BaseURL: s.get("base_url"), Currency: s.get("currency"),
		}), true
	})
	registerFactory("cryptomus", func(s Settings) (Provider, bool) {
		merchant, key := s.first("merchant_id", "merchant"), s.first("api_key", "key")
		if merchant == "" || key == "" {
			return nil, false
		}
		return NewCryptomus(CryptomusConfig{
			MerchantID: merchant, APIKey: key, BaseURL: s.get("base_url"), Currency: s.get("currency"),
		}), true
	})
	registerFactory("coingate", func(s Settings) (Provider, bool) {
		token, secret := s.get("api_token"), s.get("webhook_secret")
		if token == "" || secret == "" {
			return nil, false
		}
		return NewCoinGate(CoinGateConfig{
			APIToken: token, WebhookSecret: secret, BaseURL: s.get("base_url"), Currency: s.get("currency"),
		}), true
	})
	registerFactory("nowpayments", func(s Settings) (Provider, bool) {
		key, secret := s.get("api_key"), s.get("ipn_secret")
		if key == "" || secret == "" {
			return nil, false
		}
		return NewNowPayments(NowPaymentsConfig{
			APIKey: key, IPNSecret: secret, BaseURL: s.get("base_url"), Currency: s.get("currency"),
		}), true
	})
	registerFactory("nano", nanoFromSettings)
	registerFactory("opennode", func(s Settings) (Provider, bool) {
		key := s.first("api_key", "key")
		if key == "" {
			return nil, false
		}
		return NewOpenNode(OpenNodeConfig{APIKey: key, BaseURL: s.get("base_url"), Currency: s.get("currency")}), true
	})
	registerFactory("alipay", func(s Settings) (Provider, bool) {
		appID := s.get("app_id")
		priv, pub := s.get("private_key"), s.first("alipay_public_key", "public_key")
		if appID == "" || priv == "" || pub == "" {
			return nil, false
		}
		provider := NewAlipay(AlipayConfig{
			AppID: appID, SellerID: s.first("seller_id", "pid"), PrivateKey: priv, AlipayPublicKey: pub,
			GatewayURL: s.get("gateway_url"), Currency: s.get("currency"),
			Subject: s.first("subject", "product_name"),
		})
		if provider == nil {
			return nil, false
		}
		return provider, true
	})
	registerFactory("wechatpay", func(s Settings) (Provider, bool) {
		mchID, appID, serial := s.get("mch_id"), s.get("app_id"), s.get("serial_no")
		priv := s.get("private_key")
		apiV3Key := s.first("api_v3_key", "apiv3_key")
		platformCert := s.first("platform_cert", "platform_certificate")
		if mchID == "" || appID == "" || serial == "" || priv == "" || apiV3Key == "" || platformCert == "" {
			return nil, false
		}
		provider := NewWeChatPay(WeChatPayConfig{
			MchID: mchID, AppID: appID, SerialNo: serial, PrivateKey: priv,
			APIV3Key: apiV3Key, PlatformCert: platformCert,
			BaseURL: s.get("base_url"), Currency: s.get("currency"),
		})
		if provider == nil {
			return nil, false
		}
		return provider, true
	})
}
