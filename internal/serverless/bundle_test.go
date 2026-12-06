package serverless

import (
	"strings"
	"testing"
)

func TestBundleInlinesRelativeImportsAndKeepsSdkExternal(t *testing.T) {
	sources := map[string]string{
		"handlers/message": "import { shout } from '../lib/fmt.js';\n" +
			"import { api } from 'sdk';\n" +
			"export default async function (message) {\n" +
			"  await api.sendMessage({ chat_id: message.chat.id, text: shout(message.text) });\n" +
			"}\n",
		"lib/fmt": "export function shout(text) { return text.toUpperCase(); }\n",
	}
	out, err := Bundle("handlers/message", sources)
	if err != nil {
		t.Fatalf("Bundle: %v", err)
	}
	if !strings.Contains(out, `require("sdk")`) {
		t.Fatalf("sdk must stay external:\n%s", out)
	}
	if strings.Contains(out, `require("../lib/fmt`) || strings.Contains(out, `require('./fmt`) {
		t.Fatalf("relative import should have been inlined:\n%s", out)
	}
	if !strings.Contains(out, "toUpperCase") || !strings.Contains(out, "module.exports") ||
		!strings.Contains(out, "message_default") {
		t.Fatalf("bundle missing handler body or default export:\n%s", out)
	}
}

func TestBundleRejectsNpmImportAndUnknownEntry(t *testing.T) {
	if _, err := Bundle("handlers/message", map[string]string{
		"handlers/message": "import { z } from 'zod';\nexport default () => z;\n",
	}); err == nil {
		t.Fatal("an npm import must fail to bundle")
	}
	if _, err := Bundle("handlers/missing", map[string]string{}); err == nil {
		t.Fatal("an unknown entry module must fail")
	}
	if _, err := Bundle("handlers/a/b", map[string]string{"handlers/a/b": "export default 1"}); err == nil {
		t.Fatal("an invalid module name must fail")
	}
}

func TestBundleSdkSubmodulesStayExternal(t *testing.T) {
	out, err := Bundle("handlers/message", map[string]string{
		"handlers/message": "import { sql } from 'sdk/db';\nexport default () => sql`select 1`;\n",
	})
	if err != nil {
		t.Fatalf("Bundle: %v", err)
	}
	if !strings.Contains(out, `require("sdk/db")`) {
		t.Fatalf("sdk/db must stay external:\n%s", out)
	}
}
