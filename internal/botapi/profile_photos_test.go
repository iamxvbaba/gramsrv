package botapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"telesrv/internal/domain"
)

func TestGetUserProfilePhotos(t *testing.T) {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	gateway := &fakeBotAPIGateway{
		profilePhotos: []domain.Photo{{
			ID:         77,
			AccessHash: 8,
			DCID:       2,
			Sizes: []domain.PhotoSize{
				{Kind: domain.PhotoSizeKindDefault, Type: "m", W: 320, H: 240, Size: 1234},
			},
		}},
		profilePhotosTotal: 3,
	}
	h := (&handler{bots: bots, gateway: gateway}).routes()
	rec := performBotAPIRequest(t, h, bots.profile, "getUserProfilePhotos", `{"user_id":2001,"offset":1,"limit":2}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !gateway.profilePhotosCalled || gateway.profilePhotosUserID != 2001 || gateway.profilePhotosOffset != 1 || gateway.profilePhotosLimit != 2 {
		t.Fatalf("gateway call = called:%v user:%d offset:%d limit:%d", gateway.profilePhotosCalled, gateway.profilePhotosUserID, gateway.profilePhotosOffset, gateway.profilePhotosLimit)
	}
	var response struct {
		OK     bool `json:"ok"`
		Result struct {
			TotalCount int                `json:"total_count"`
			Photos     [][]map[string]any `json:"photos"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !response.OK || response.Result.TotalCount != 3 || len(response.Result.Photos) != 1 || len(response.Result.Photos[0]) != 1 {
		t.Fatalf("response = %+v body=%s", response, rec.Body.String())
	}
	photo := response.Result.Photos[0][0]
	if photo["width"] != float64(320) || photo["height"] != float64(240) || photo["file_size"] != float64(1234) {
		t.Fatalf("photo size = %#v", photo)
	}
	fileID, _ := photo["file_id"].(string)
	if location, ok := decodeBotAPIFileID(fileID, 1001); !ok || location != "photo:77:m" {
		t.Fatalf("file_id %q decoded=%q ok=%v, want photo:77:m", fileID, location, ok)
	}
}

func TestGetUserProfilePhotosValidation(t *testing.T) {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	gateway := &fakeBotAPIGateway{}
	h := (&handler{bots: bots, gateway: gateway}).routes()
	tests := []struct {
		name string
		body string
		want string
	}{
		{name: "missing user", body: `{}`, want: "USER_ID_INVALID"},
		{name: "negative user", body: `{"user_id":-1}`, want: "USER_ID_INVALID"},
		{name: "negative offset", body: `{"user_id":2001,"offset":-1}`, want: "OFFSET_INVALID"},
		{name: "zero limit", body: `{"user_id":2001,"limit":0}`, want: "LIMIT_INVALID"},
		{name: "large limit", body: `{"user_id":2001,"limit":101}`, want: "LIMIT_INVALID"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := performBotAPIRequest(t, h, bots.profile, "getUserProfilePhotos", tc.body)
			if rec.Code != http.StatusBadRequest || !containsString(rec.Body.String(), tc.want) {
				t.Fatalf("status=%d body=%s, want 400 %s", rec.Code, rec.Body.String(), tc.want)
			}
		})
	}
	if gateway.profilePhotosCalled {
		t.Fatal("invalid request reached gateway")
	}
}
