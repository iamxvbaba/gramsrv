package web

import (
	"fmt"
	"strings"
)

// The public pages are anonymous, so the language is resolved per request from
// Accept-Language and falls back to the operator's configured default. Only the
// strings the server renders are translated; user content (titles, bios,
// descriptions) is shown exactly as stored.
//
// Every page data struct embeds Translator, so a template renders localized
// strings with {{.Tr "key"}} (and {{.Lang}}) and a custom template (see #188)
// can localize the same way.
type Translator struct {
	lang   string
	values map[string]string
}

// Tr renders one key, formatting the values of the active language (or the
// English source string when a translation is missing).
func (t Translator) Tr(key string, args ...any) string {
	value, ok := t.values[key]
	if !ok {
		value = catalogEnglish[key]
	}
	if len(args) == 0 {
		return value
	}
	return fmt.Sprintf(value, args...)
}

func (t Translator) Lang() string { return t.lang }

// resolveLanguage picks the first supported language named in an Accept-Language
// header, else the fallback. Matching is on the primary subtag, so "zh-Hans-CN"
// resolves to zh and "ru-RU" to ru.
func resolveLanguage(acceptLanguage, fallback string) string {
	fallback = normalizeLanguage(fallback)
	if fallback == "" {
		fallback = "en"
	}
	for _, part := range strings.Split(acceptLanguage, ",") {
		tag := strings.ToLower(strings.TrimSpace(strings.SplitN(part, ";", 2)[0]))
		switch {
		case strings.HasPrefix(tag, "zh"):
			return "zh"
		case strings.HasPrefix(tag, "ru"):
			return "ru"
		case strings.HasPrefix(tag, "en"):
			return "en"
		}
	}
	return fallback
}

// normalizeLanguage maps an operator-configured value to one of the supported
// tags, or "" when it is not one. "zh-CN" and "zh-Hans" both normalize to "zh".
func normalizeLanguage(value string) string {
	tag := strings.ToLower(strings.TrimSpace(value))
	switch {
	case tag == "":
		return ""
	case strings.HasPrefix(tag, "zh"):
		return "zh"
	case strings.HasPrefix(tag, "ru"):
		return "ru"
	case strings.HasPrefix(tag, "en"):
		return "en"
	}
	return ""
}

func newTranslator(lang string) Translator {
	if lang == "" {
		lang = "en"
	}
	values := catalogEnglish
	switch lang {
	case "zh":
		values = catalogChinese
	case "ru":
		values = catalogRussian
	}
	return Translator{lang: lang, values: values}
}

// catalogEnglish is the source of truth; every other catalog falls back to it
// per key. Values may contain %s verbs filled by Tr's arguments.
var catalogEnglish = map[string]string{
	"verified":           "Verified",
	"profilePhotoAlt":    "%s profile photo",
	"home":               "%s home",
	"openInWeb":          "Open in Web",
	"openInApp":          "Open in %s",
	"legacyPrefix":       "Old test clients only:",
	"legacyLink":         "open with tg://",
	"footer":             "If you have %s, this page can open the chat directly.",
	"startBot":           "Start Bot",
	"viewChannel":        "View Channel",
	"viewGroup":          "View Group",
	"sendMessage":        "Send Message",
	"kindSharedFolder":   "shared folder",
	"descSharedFolder":   "This page opens the app so you can preview and add this shared folder.",
	"kindInviteLink":     "invite link",
	"descInviteLink":     "This page opens the app so you can preview and join this chat.",
	"kindGift":           "collectible gift",
	"descGift":           "This collectible was created from a gift on %s. Open it in the app to view its current details.",
	"kindStickerSet":     "sticker set",
	"kindEmojiSet":       "custom emoji set",
	"kindMaskSet":        "mask set",
	"descSet":            "This page opens the app so you can preview and install the set. Files are still fetched by the app through MTProto.",
	"nounSticker":        "sticker",
	"nounStickers":       "stickers",
	"nounCustomEmoji":    "custom emoji",
	"notFoundTitle":      "Username not found",
	"notFoundActive":     "@%s is not an active public %s username.",
	"notFoundInvalid":    "This is not a valid public %s username.",
	"backTo":             "Back to %s",
	"extraBot":           "bot",
	"extraSubscriber":    "subscriber",
	"extraSubscribers":   "subscribers",
	"extraMember":        "member",
	"extraMembers":       "members",
	"descBotOpen":        "Open %s to start a chat with this bot.",
	"descChannelOpen":    "Open %s to view and join this channel.",
	"descSupergroupOpen": "Open %s to view and join this group.",
	"descUserOpen":       "Open %s to send a message to @%s.",
}

var catalogChinese = map[string]string{
	"verified":           "已验证",
	"profilePhotoAlt":    "%s 的头像",
	"home":               "%s 首页",
	"openInWeb":          "在网页中打开",
	"openInApp":          "在 %s 中打开",
	"legacyPrefix":       "仅旧测试客户端:",
	"legacyLink":         "用 tg:// 打开",
	"footer":             "如果你安装了 %s,本页可直接打开聊天。",
	"startBot":           "启动机器人",
	"viewChannel":        "查看频道",
	"viewGroup":          "查看群组",
	"sendMessage":        "发送消息",
	"kindSharedFolder":   "共享文件夹",
	"descSharedFolder":   "本页会打开应用,以便预览并添加此共享文件夹。",
	"kindInviteLink":     "邀请链接",
	"descInviteLink":     "本页会打开应用,以便预览并加入此聊天。",
	"kindGift":           "收藏礼物",
	"descGift":           "此收藏品来自 %s 上的礼物。在应用中打开以查看当前详情。",
	"kindStickerSet":     "贴纸包",
	"kindEmojiSet":       "自定义表情包",
	"kindMaskSet":        "面具包",
	"descSet":            "本页会打开应用,以便预览并安装该贴纸包。文件仍由应用通过 MTProto 获取。",
	"nounSticker":        "贴纸",
	"nounStickers":       "贴纸",
	"nounCustomEmoji":    "自定义表情",
	"notFoundTitle":      "未找到用户名",
	"notFoundActive":     "@%s 不是有效的公开 %s 用户名。",
	"notFoundInvalid":    "这不是有效的公开 %s 用户名。",
	"backTo":             "返回 %s",
	"extraBot":           "机器人",
	"extraSubscriber":    "位订阅者",
	"extraSubscribers":   "位订阅者",
	"extraMember":        "位成员",
	"extraMembers":       "位成员",
	"descBotOpen":        "打开 %s 与此机器人聊天。",
	"descChannelOpen":    "打开 %s 查看并加入此频道。",
	"descSupergroupOpen": "打开 %s 查看并加入此群组。",
	"descUserOpen":       "打开 %s 向 @%s 发送消息。",
}

var catalogRussian = map[string]string{
	"verified":           "Подтверждён",
	"profilePhotoAlt":    "Фото профиля %s",
	"home":               "Главная %s",
	"openInWeb":          "Открыть в веб",
	"openInApp":          "Открыть в %s",
	"legacyPrefix":       "Только для старых тестовых клиентов:",
	"legacyLink":         "открыть через tg://",
	"footer":             "Если у вас есть %s, эта страница откроет чат напрямую.",
	"startBot":           "Открыть бота",
	"viewChannel":        "Открыть канал",
	"viewGroup":          "Открыть группу",
	"sendMessage":        "Написать",
	"kindSharedFolder":   "общая папка",
	"descSharedFolder":   "Эта страница откроет приложение, чтобы просмотреть и добавить общую папку.",
	"kindInviteLink":     "ссылка-приглашение",
	"descInviteLink":     "Эта страница откроет приложение, чтобы просмотреть и присоединиться к чату.",
	"kindGift":           "коллекционный подарок",
	"descGift":           "Этот предмет создан из подарка в %s. Откройте его в приложении, чтобы увидеть актуальные данные.",
	"kindStickerSet":     "набор стикеров",
	"kindEmojiSet":       "набор эмодзи",
	"kindMaskSet":        "набор масок",
	"descSet":            "Эта страница откроет приложение, чтобы просмотреть и установить набор. Файлы по-прежнему загружаются приложением по MTProto.",
	"nounSticker":        "стикер",
	"nounStickers":       "стикеров",
	"nounCustomEmoji":    "эмодзи",
	"notFoundTitle":      "Имя пользователя не найдено",
	"notFoundActive":     "@%s не является активным публичным именем %s.",
	"notFoundInvalid":    "Это недопустимое публичное имя пользователя %s.",
	"backTo":             "Назад в %s",
	"extraBot":           "бот",
	"extraSubscriber":    "подписчик",
	"extraSubscribers":   "подписчиков",
	"extraMember":        "участник",
	"extraMembers":       "участников",
	"descBotOpen":        "Откройте %s, чтобы начать чат с этим ботом.",
	"descChannelOpen":    "Откройте %s, чтобы просмотреть и присоединиться к каналу.",
	"descSupergroupOpen": "Откройте %s, чтобы просмотреть и присоединиться к группе.",
	"descUserOpen":       "Откройте %s, чтобы написать @%s.",
}
