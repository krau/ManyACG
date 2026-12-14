package handlers

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/krau/ManyACG/internal/interface/telegram/handlers/utils"
	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegohandler"
	"github.com/mymmrac/telego/telegoutil"
	"github.com/samber/oops"
)

func InspectVisionPicture(ctx *telegohandler.Context, message telego.Message) error {
	serv, err := requireService(ctx)
	if err != nil {
		return err
	}
	if message.From == nil {
		return nil
	}
	if _, err := serv.GetAdminByTelegramID(ctx, message.From.ID); err != nil {
		return oops.Errorf("get admin by telegram id %d failed: %w", message.From.ID, err)
	}
	if !serv.VisionEnabled() {
		utils.ReplyMessageWithHTML(ctx, message, "目标检测未启用")
		return nil
	}

	target := message.ReplyToMessage
	if target == nil && (len(message.Photo) > 0 || message.Document != nil) {
		target = &message
	}
	if target == nil {
		helpText := "[管理员] <b>使用 /vision 回复一条图片消息（或发送图片时附带 /vision），将执行目标检测并返回可视化框图与 JSON 结果</b>"
		utils.ReplyMessageWithHTML(ctx, message, helpText)
		return nil
	}

	statusMsg, err := utils.ReplyMessage(ctx, message, "推理中...")
	if err != nil {
		return oops.Wrapf(err, "reply message failed")
	}
	editErr := func(text string) {
		_, _ = ctx.Bot().EditMessageText(ctx, &telego.EditMessageTextParams{
			ChatID:    statusMsg.Chat.ChatID(),
			MessageID: statusMsg.GetMessageID(),
			Text:      text,
			ParseMode: telego.ModeHTML,
		})
	}

	data, err := utils.GetMessageImageFile(ctx, target)
	if err != nil {
		editErr(fmt.Sprintf("获取图片失败\n<code>%s</code>", utils.EscapeHTML(err.Error())))
		return nil
	}

	res, err := serv.InspectVisionImageBytes(ctx, data)
	if err != nil {
		editErr(fmt.Sprintf("推理失败\n<code>%s</code>", utils.EscapeHTML(err.Error())))
		return nil
	}

	labels := make([]string, 0, len(res.ByLabel))
	for label := range res.ByLabel {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	labelParts := make([]string, 0, len(labels))
	for _, label := range labels {
		labelParts = append(labelParts, fmt.Sprintf("%s:%d", label, res.ByLabel[label]))
	}
	labelSummary := "无"
	if len(labelParts) > 0 {
		labelSummary = strings.Join(labelParts, ", ")
	}

	caption := fmt.Sprintf(
		"<b>检测完成</b> (%dx%d · %dms)\n对象: <b>%d</b> · 人物: <b>%d</b>\n类别: <code>%s</code>\n模型: <code>%s</code> (<code>%s</code>)",
		res.Width, res.Height, res.DurationMS,
		res.Total, res.Subjects,
		utils.EscapeHTML(labelSummary),
		utils.EscapeHTML(res.Model),
		utils.EscapeHTML(res.PipelineVersion),
	)

	replyParams := &telego.ReplyParameters{MessageID: message.MessageID}
	if _, err := ctx.Bot().SendPhoto(ctx, telegoutil.Photo(
		message.Chat.ChatID(),
		telegoutil.FileFromBytes(res.VisualJPEG, "vision_preview.jpg"),
	).WithCaption(caption).WithParseMode(telego.ModeHTML).WithReplyParameters(replyParams)); err != nil {
		editErr(fmt.Sprintf("发送可视化图失败\n<code>%s</code>", utils.EscapeHTML(err.Error())))
		return nil
	}

	encoded, err := json.MarshalIndent(res, "", "  ")
	if err == nil {
		_, _ = ctx.Bot().SendDocument(ctx, telegoutil.Document(
			message.Chat.ChatID(),
			telegoutil.FileFromBytes(encoded, "vision_result.json"),
		).WithReplyParameters(replyParams))
	}

	_ = ctx.Bot().DeleteMessage(ctx, &telego.DeleteMessageParams{
		ChatID:    statusMsg.Chat.ChatID(),
		MessageID: statusMsg.GetMessageID(),
	})
	return nil
}
