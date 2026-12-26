package main

import (
	"context"
	"strings"
)

const tgInviteHelp = "Закрытый отряд. Попроси командира выдать приглашение через /invite. Открой его ссылку или отправь мне /start код. Если профиль уже есть, используй код привязки из портала."

const tgLoginExpired = "Этот запрос на вход уже недоступен. Начни вход заново в своём браузере."

type tgBrowserLoginHub interface {
	claimBrowserLogin(id string, uid int64) (string, error)
	decideBrowserLogin(id string, uid int64, approve bool) bool
}

func (b *tgBot) promptBrowserLogin(ctx context.Context, uid int64, id string) {
	h, ok := b.h.(tgBrowserLoginHub)
	if !ok {
		b.send(ctx, uid, tgText(tgLoginExpired))
		return
	}
	check, err := h.claimBrowserLogin(id, uid)
	if err != nil {
		text := tgLoginExpired
		switch err {
		case errAccess:
			text = tgInviteHelp
		case errStorage:
			text = err.Error()
		}
		b.send(ctx, uid, tgText(text))
		return
	}
	b.send(ctx, uid, tgPanel{
		text: "Вход в Штаб из браузера\n\nНомер для сверки: " + check +
			"\n\nПодтверди, только если сам начал вход и видишь этот номер в своём браузере. " +
			"Если тебе прислали ссылку или номер не совпадает, нажми «Отклонить». Подтверждение чужой ссылки откроет другому человеку доступ к твоему профилю.",
		protect: true,
		rows: [][]tgButton{{
			{Text: "Подтвердить вход", Data: "login:approve:" + id},
			{Text: "Отклонить", Data: "login:deny:" + id},
		}},
	})
}

func (b *tgBot) answerBrowserLogin(ctx context.Context, cb tgCallback) {
	h, ok := b.h.(tgBrowserLoginHub)
	action, id, _ := strings.Cut(strings.TrimPrefix(cb.Data, "login:"), ":")
	if !ok || (action != "approve" && action != "deny") || !h.decideBrowserLogin(id, cb.From.ID, action == "approve") {
		b.answer(ctx, cb.ID, tgLoginExpired)
		return
	}
	text := "Вход отклонён."
	if action == "approve" {
		text = "Вход подтверждён. Вернись в свой браузер."
	}
	b.answer(ctx, cb.ID, text)
	b.edit(ctx, cb.From.ID, cb.Message.ID, tgText(text))
}
