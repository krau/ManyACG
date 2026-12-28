package utils

import (
	"context"
	"fmt"
	"html/template"
	"mime"
	"path/filepath"
	"strings"

	"github.com/duke-git/lancet/v2/strutil"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/interface/telegram/metautil"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegohandler"
	"github.com/mymmrac/telego/telegoutil"
	"github.com/samber/oops"
)

func ReplyMessageWithHTML(ctx *telegohandler.Context, message telego.Message, text string) (*telego.Message, error) {
	return ctx.Bot().SendMessage(ctx, telegoutil.Message(message.Chat.ChatID(), text).WithReplyParameters(
		&telego.ReplyParameters{
			MessageID: message.MessageID,
		},
	).WithParseMode(telego.ModeHTML))
}

func ReplyMessage(ctx *telegohandler.Context, message telego.Message, text string) (*telego.Message, error) {
	return ctx.Bot().SendMessage(ctx, telegoutil.Message(message.Chat.ChatID(), text).WithReplyParameters(
		&telego.ReplyParameters{
			MessageID: message.MessageID,
		},
	))
}

func FindSourceURLInMessage(ctx context.Context, serv *service.Service, message *telego.Message) string {
	if message == nil {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(message.Text)
	sb.WriteString(" ")
	sb.WriteString(message.Caption)
	sb.WriteString(" ")
	for _, entity := range message.Entities {
		if entity.Type == telego.EntityTypeTextLink {
			sb.WriteString(entity.URL)
			sb.WriteString(" ")
		}
	}
	for _, entity := range message.CaptionEntities {
		if entity.Type == telego.EntityTypeTextLink {
			sb.WriteString(entity.URL)
			sb.WriteString(" ")
		}
	}
	return serv.FindSourceURLInText(ctx, sb.String())
}

var tagCharsReplacer = strings.NewReplacer(
	":", "_",
	"：", "_",
	"-", "_",
	"（", "_",
	"）", "_",
	"「", "_",
	"」", "_",
	"*", "_",
	"?", "",
	"/", " #",
	" ", "_",
)

var htmlEscapeReplacer = strings.NewReplacer(
	`&`, "&amp;",
	`<`, "&lt;",
	`>`, "&gt;",
)

// https://core.telegram.org/bots/api#html-style
func EscapeHTML(s string) string {
	return htmlEscapeReplacer.Replace(s)
}

const defaultArtworkTemplate = `
{{- if .HasHTTPURL }}<a href='{{.SourceURL}}'><b>{{.Title}}</b></a>{{- else }}<b>{{.Title}}</b>{{- end }} / <b>{{.ArtistName}}</b>
{{- if .Description }}
<blockquote expandable=true>{{.Description}}</blockquote>
{{- end }}
{{- if .Tags }}
<blockquote expandable=true>{{.Tags}}</blockquote>
{{- end }}
`

func isHTTPURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func FormatArtworkTitleHTML(sourceURL, title string) string {
	escapedTitle := EscapeHTML(title)
	if isHTTPURL(sourceURL) {
		return fmt.Sprintf(`<a href="%s">%s</a>`, EscapeHTML(sourceURL), escapedTitle)
	}
	return fmt.Sprintf("<b>%s</b>", escapedTitle)
}

type ArtworkCaptionData struct {
	ID          string
	SourceURL   string
	HasHTTPURL  bool
	Title       string
	ArtistName  string
	Description template.HTML
	Tags        template.HTML
	// 用于对未发布到频道的作品的标记
	IsCache bool
}

func ArtworkHTMLCaption(artwork shared.ArtworkLike) string {
	tmplStr := defaultArtworkTemplate
	if runtimecfg.Get().Telegram.CaptionTemplate != "" {
		tmplStr = runtimecfg.Get().Telegram.CaptionTemplate
	}
	tmpl, err := template.New("artwork").Parse(tmplStr)
	if err != nil {
		log.Errorf("parse artwork caption template: %s", err)
		return artworkHTMLCaptionFallback(artwork)
	}

	sourceUrl := artwork.GetSourceURL()
	title := EscapeHTML(artwork.GetTitle())
	artistName := EscapeHTML(artwork.GetArtist().GetName())
	description := EscapeHTML(strutil.Ellipsis(artwork.GetDescription(), 500))

	tags := ""
	for _, tag := range artwork.GetTags() {
		if len(tags)+len(tag) > 200 {
			break
		}
		tag = tagCharsReplacer.Replace(tag)
		tag = strings.Trim(tag, "_")
		tags += "#" + strings.TrimSpace(EscapeHTML(tag)) + " "
	}

	cached, ok1 := artwork.(*entity.CachedArtwork)
	if ok1 {
		ok1 = cached.Status == shared.ArtworkStatusCached
	}
	_, ok2 := artwork.(*entity.CachedArtworkData)
	isCache := ok1 || ok2
	data := ArtworkCaptionData{
		SourceURL:  sourceUrl,
		HasHTTPURL: isHTTPURL(sourceUrl),
		Title:      title,
		ArtistName: artistName,
		IsCache:    isCache,
	}
	if description != "" {
		data.Description = template.HTML(description)
	}
	if tags != "" {
		data.Tags = template.HTML(tags)
	}
	data.ID = artwork.GetID()

	var sb strings.Builder
	if err := tmpl.Execute(&sb, data); err != nil {
		log.Errorf("execute artwork caption template: %s", err)
		return artworkHTMLCaptionFallback(artwork)
	}

	return strings.TrimSpace(sb.String())
}

func artworkHTMLCaptionFallback(artwork shared.ArtworkLike) string {
	sourceUrl := artwork.GetSourceURL()
	title := EscapeHTML(artwork.GetTitle())
	artistName := EscapeHTML(artwork.GetArtist().GetName())
	description := EscapeHTML(strutil.Ellipsis(artwork.GetDescription(), 500))

	tags := ""
	for _, tag := range artwork.GetTags() {
		if len(tags)+len(tag) > 200 {
			break
		}
		tag = tagCharsReplacer.Replace(tag)
		tag = strings.Trim(tag, "_")
		tags += "#" + strings.TrimSpace(EscapeHTML(tag)) + " "
	}

	var tmpl string
	var args []any
	if isHTTPURL(sourceUrl) {
		safeURL := strings.ReplaceAll(sourceUrl, "'", "%27")
		tmpl = "<a href='%s'><b>%s</b></a> / <b>%s</b>"
		args = []any{safeURL, title, artistName}
	} else {
		tmpl = "<b>%s</b> / <b>%s</b>"
		args = []any{title, artistName}
	}

	if description != "" {
		tmpl += "\n<blockquote expandable=true>%s</blockquote>"
		args = append(args, description)
	}
	if tags != "" {
		tmpl += "\n<blockquote expandable=true>%s</blockquote>"
		args = append(args, tags)
	}

	caption := fmt.Sprintf(tmpl, args...)
	return caption
}

func GetMssageOriginChannel(message *telego.Message) *telego.MessageOriginChannel {
	if message.ForwardOrigin == nil {
		return nil
	}
	if message.ForwardOrigin.OriginType() == telego.OriginTypeChannel {
		return message.ForwardOrigin.(*telego.MessageOriginChannel)
	} else {
		return nil
	}
}

func GetPostedArtworkInlineKeyboardButton(artwork *entity.Artwork, meta *metautil.MetaData) []telego.InlineKeyboardButton {
	var detailsURL string
	if meta.SiteURL() != "" {
		detailsURL = fmt.Sprintf("%s/artwork/%s", meta.SiteURL(), artwork.ID.Hex())
	} else if isHTTPURL(artwork.SourceURL) {
		detailsURL = artwork.SourceURL
	}
	hasValidTelegramInfo := meta.ChannelChatID().ID != 0 || meta.ChannelChatID().Username != ""
	if first := artwork.FirstMedia(); hasValidTelegramInfo && first != nil && first.GetTelegramInfo().MessageID(meta.ChannelChatID().ID) != 0 {
		detailsURL = meta.ChannelMessageURL(first.GetTelegramInfo().MessageID(meta.ChannelChatID().ID))
	}
	var buttons []telego.InlineKeyboardButton
	if isHTTPURL(detailsURL) {
		buttons = append(buttons, telegoutil.InlineKeyboardButton("详情").WithURL(detailsURL))
	}
	buttons = append(buttons, telegoutil.InlineKeyboardButton("原图").WithURL(meta.BotDeepLink("files", artwork.ID.Hex())))
	return buttons
}

func messageImageFileID(message *telego.Message) string {
	if message == nil {
		return ""
	}
	if n := len(message.Photo); n > 0 {
		return message.Photo[n-1].FileID
	}
	doc := message.Document
	if doc == nil {
		return ""
	}
	mimeType, _, _ := mime.ParseMediaType(doc.MimeType)
	if mimeType == "" || mimeType == "application/octet-stream" {
		mimeType = mime.TypeByExtension(filepath.Ext(doc.FileName))
	}
	if strings.HasPrefix(mimeType, "image/") {
		return doc.FileID
	}
	return ""
}

func GetMessageImageFile(ctx *telegohandler.Context, message *telego.Message) ([]byte, error) {
	fileID := messageImageFileID(message)
	if fileID == "" {
		return nil, oops.New("not a photo message")
	}
	tfile, err := ctx.Bot().GetFile(ctx, &telego.GetFileParams{FileID: fileID})
	if err != nil {
		return nil, oops.Wrapf(err, "get file info failed")
	}
	return telegoutil.DownloadFile(ctx.Bot().FileDownloadURL(tfile.FilePath))
}
