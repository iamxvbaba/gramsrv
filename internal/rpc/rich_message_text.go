package rpc

import (
	"strconv"
	"strings"

	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

// richTextPlainText flattens a rich text tree into its visible plain text.
// Formatting wrappers are stripped while all text and custom emoji
// alternative text is preserved.
func richTextPlainText(text tg.RichTextClass) string {
	var out strings.Builder
	writeRichText(&out, text, 0)
	return out.String()
}

func writeRichText(out *strings.Builder, text tg.RichTextClass, depth int) {
	if text == nil || depth > 32 {
		return
	}
	switch value := text.(type) {
	case *tg.TextEmpty:
	case *tg.TextPlain:
		out.WriteString(value.Text)
	case *tg.TextConcat:
		for _, child := range value.Texts {
			writeRichText(out, child, depth+1)
		}
	case *tg.TextBold:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextItalic:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextUnderline:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextStrike:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextFixed:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextSubscript:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextSuperscript:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextMarked:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextSpoiler:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextURL:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextEmail:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextPhone:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextMention:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextHashtag:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextBotCommand:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextCashtag:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextAutoURL:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextAutoEmail:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextAutoPhone:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextBankCard:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextAnchor:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextMentionName:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextDate:
		writeRichText(out, value.Text, depth+1)
	case *tg.TextCustomEmoji:
		out.WriteString(value.Alt)
	case *tg.TextMath:
		out.WriteString(value.Source)
	}
}

type richTextLines struct {
	out strings.Builder
}

func (w *richTextLines) line(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if w.out.Len() > 0 {
		w.out.WriteByte('\n')
	}
	w.out.WriteString(text)
}

func (w *richTextLines) caption(caption tg.PageCaption) {
	w.line(richTextPlainText(caption.Text))
	w.line(richTextPlainText(caption.Credit))
}

// richBlocksPlainText flattens common page blocks into visible plain text.
// Non-text-only blocks are represented by their captions and nested text
// blocks; unsupported decorative blocks are ignored.
func richBlocksPlainText(blocks []tg.PageBlockClass) string {
	var out richTextLines
	writeRichBlocks(&out, blocks, 0)
	return strings.TrimSpace(out.out.String())
}

func writeRichBlocks(out *richTextLines, blocks []tg.PageBlockClass, depth int) {
	if depth > 32 {
		return
	}
	for _, block := range blocks {
		writeRichBlock(out, block, depth+1)
	}
}

func writeRichBlock(out *richTextLines, block tg.PageBlockClass, depth int) {
	if block == nil || depth > 32 {
		return
	}
	switch value := block.(type) {
	case *tg.PageBlockParagraph:
		out.line(richTextPlainText(value.Text))
	case *tg.PageBlockTitle:
		out.line(richTextPlainText(value.Text))
	case *tg.PageBlockSubtitle:
		out.line(richTextPlainText(value.Text))
	case *tg.PageBlockHeader:
		out.line(richTextPlainText(value.Text))
	case *tg.PageBlockSubheader:
		out.line(richTextPlainText(value.Text))
	case *tg.PageBlockKicker:
		out.line(richTextPlainText(value.Text))
	case *tg.PageBlockHeading1:
		out.line(richTextPlainText(value.Text))
	case *tg.PageBlockHeading2:
		out.line(richTextPlainText(value.Text))
	case *tg.PageBlockHeading3:
		out.line(richTextPlainText(value.Text))
	case *tg.PageBlockHeading4:
		out.line(richTextPlainText(value.Text))
	case *tg.PageBlockHeading5:
		out.line(richTextPlainText(value.Text))
	case *tg.PageBlockHeading6:
		out.line(richTextPlainText(value.Text))
	case *tg.PageBlockPreformatted:
		out.line(richTextPlainText(value.Text))
	case *tg.PageBlockFooter:
		out.line(richTextPlainText(value.Text))
	case *tg.PageBlockThinking:
		out.line(richTextPlainText(value.Text))
	case *tg.PageBlockPullquote:
		out.line(richTextPlainText(value.Text))
		out.line(richTextPlainText(value.Caption))
	case *tg.PageBlockBlockquote:
		out.line(richTextPlainText(value.Text))
		out.line(richTextPlainText(value.Caption))
	case *tg.PageBlockBlockquoteBlocks:
		writeRichBlocks(out, value.Blocks, depth)
		out.line(richTextPlainText(value.Caption))
	case *tg.PageBlockMath:
		out.line(value.Source)
	case *tg.PageBlockAuthorDate:
		out.line(richTextPlainText(value.Author))
	case *tg.PageBlockDetails:
		out.line(richTextPlainText(value.Title))
		writeRichBlocks(out, value.Blocks, depth)
	case *tg.PageBlockList:
		writeUnorderedList(out, value.Items, depth)
	case *tg.PageBlockOrderedList:
		writeOrderedList(out, value.Items, depth)
	case *tg.PageBlockTable:
		out.line(richTextPlainText(value.Title))
		for _, row := range value.Rows {
			cells := make([]string, 0, len(row.Cells))
			for _, cell := range row.Cells {
				cells = append(cells, strings.TrimSpace(richTextPlainText(cell.Text)))
			}
			out.line(strings.Join(cells, " | "))
		}
	case *tg.PageBlockCollage:
		writeRichBlocks(out, value.Items, depth)
		out.caption(value.Caption)
	case *tg.PageBlockSlideshow:
		writeRichBlocks(out, value.Items, depth)
		out.caption(value.Caption)
	case *tg.PageBlockCover:
		writeRichBlock(out, value.Cover, depth)
	case *tg.PageBlockEmbed:
		out.caption(value.Caption)
	case *tg.PageBlockEmbedPost:
		out.line(value.Author)
		writeRichBlocks(out, value.Blocks, depth)
		out.caption(value.Caption)
	case *tg.PageBlockRelatedArticles:
		out.line(richTextPlainText(value.Title))
		for _, article := range value.Articles {
			out.line(article.Title)
			out.line(article.Description)
		}
	case *tg.PageBlockPhoto:
		out.caption(value.Caption)
	case *tg.PageBlockVideo:
		out.caption(value.Caption)
	case *tg.PageBlockAudio:
		out.caption(value.Caption)
	case *tg.PageBlockDocument:
		out.caption(value.Caption)
	case *tg.PageBlockMap:
		out.caption(value.Caption)
	}
}

func writeUnorderedList(out *richTextLines, items []tg.PageListItemClass, depth int) {
	for _, raw := range items {
		switch item := raw.(type) {
		case *tg.PageListItemText:
			out.line(listPrefix(item.Checkbox, item.Checked, "- ") + richTextPlainText(item.Text))
		case *tg.PageListItemBlocks:
			prefix := listPrefix(item.Checkbox, item.Checked, "- ")
			var nested richTextLines
			writeRichBlocks(&nested, item.Blocks, depth)
			out.line(prefix + nested.out.String())
		}
	}
}

func writeOrderedList(out *richTextLines, items []tg.PageListOrderedItemClass, depth int) {
	for index, raw := range items {
		switch item := raw.(type) {
		case *tg.PageListOrderedItemText:
			label := orderedListLabel(item.Num, item.Value, index)
			prefix := label + ". "
			if item.Checkbox {
				prefix = listPrefix(true, item.Checked, prefix)
			}
			out.line(prefix + richTextPlainText(item.Text))
		case *tg.PageListOrderedItemBlocks:
			label := orderedListLabel(item.Num, item.Value, index)
			prefix := label + ". "
			if item.Checkbox {
				prefix = listPrefix(true, item.Checked, prefix)
			}
			var nested richTextLines
			writeRichBlocks(&nested, item.Blocks, depth)
			out.line(prefix + nested.out.String())
		}
	}
}

func listPrefix(checkbox, checked bool, base string) string {
	if !checkbox {
		return base
	}
	if checked {
		return "[x] " + base
	}
	return "[ ] " + base
}

func orderedListLabel(num string, value, index int) string {
	if trimmed := strings.TrimSpace(num); trimmed != "" {
		return trimmed
	}
	if value > 0 {
		return strconv.Itoa(value)
	}
	return strconv.Itoa(index + 1)
}

// richMessageDisplayText decodes a stored rich message and flattens its blocks
// to visible plain text. ok is false when the stored snapshot is empty or has
// no visible text, letting callers fall back to the message body.
func richMessageDisplayText(rich *domain.MessageRichMessage) (text string, rtl bool, ok bool) {
	if rich == nil || rich.IsZero() {
		return "", false, false
	}
	decoded, err := tgRichMessage(rich)
	if err != nil || decoded == nil {
		return "", false, false
	}
	text = richBlocksPlainText(decoded.Blocks)
	if text == "" {
		return "", decoded.Rtl, false
	}
	return text, decoded.Rtl, true
}

// inputRichMessageText validates an inbound inputRichMessage (blocks, HTML or
// Markdown) and returns its visible plain text plus rtl flag. An empty visible
// text is returned as an empty string; callers decide which empty-input error
// applies.
func inputRichMessageText(input tg.InputRichMessageClass) (text string, rtl bool, err error) {
	switch value := input.(type) {
	case *tg.InputRichMessage:
		if value == nil {
			return "", false, richMessageInvalidErr()
		}
		if len(value.Photos) > richMessageMaxMedia || len(value.Documents) > richMessageMaxMedia {
			return "", value.Rtl, richMessageTooLongErr()
		}
		if len(value.Blocks) == 0 {
			if len(value.Photos) == 0 && len(value.Documents) == 0 {
				return "", value.Rtl, nil
			}
			return "", value.Rtl, richMessageInvalidErr()
		}
		if err := validateRichMessageBlocks(value.Blocks); err != nil {
			return "", value.Rtl, err
		}
		return richBlocksPlainText(value.Blocks), value.Rtl, nil
	case *tg.InputRichMessageHTML:
		if value == nil || value.HTML == "" || len(value.Files) != 0 {
			return "", false, richMessageInvalidErr()
		}
		blocks, err := parseBotAPIRichHTML(value.HTML)
		if err != nil {
			return "", value.Rtl, err
		}
		if err := validateRichMessageBlocks(blocks); err != nil {
			return "", value.Rtl, err
		}
		return richBlocksPlainText(blocks), value.Rtl, nil
	case *tg.InputRichMessageMarkdown:
		if value == nil || value.Markdown == "" || len(value.Files) != 0 {
			return "", false, richMessageInvalidErr()
		}
		blocks, err := parseBotAPIRichMarkdown(value.Markdown)
		if err != nil {
			return "", value.Rtl, err
		}
		if err := validateRichMessageBlocks(blocks); err != nil {
			return "", value.Rtl, err
		}
		return richBlocksPlainText(blocks), value.Rtl, nil
	default:
		return "", false, richMessageInvalidErr()
	}
}

func tgRichMessageParagraph(text string, rtl bool) tg.RichMessage {
	return tg.RichMessage{
		Rtl: rtl,
		Blocks: []tg.PageBlockClass{
			&tg.PageBlockParagraph{Text: &tg.TextPlain{Text: text}},
		},
	}
}
