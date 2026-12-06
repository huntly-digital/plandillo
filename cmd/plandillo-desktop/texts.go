//go:build desktop

package main

// lang is the language of the app's own texts, from desktop.SystemLang; the page has its own translations.
var lang = "en"

// texts are the Russian and Ukrainian forms of each English text; English is the key.
var texts = map[string]map[string]string{
	"ru": {
		"Board":                    "Доска",
		"Open Plandillo":           "Открыть Plandillo",
		"Today":                    "Сегодня",
		"New task":                 "Новая задача",
		"Open in browser":          "Открыть в браузере",
		"Copy MCP address":         "Скопировать адрес MCP",
		"App settings…":            "Настройки приложения…",
		"Local board":              "Локальная доска",
		"Quit Plandillo":           "Завершить Plandillo",
		"An agent finished a task": "Агент завершил задачу",
		"Today's plan":             "План на сегодня",
		"Tasks for today: %d":      "Задач на сегодня: %d",
		"Nothing planned for today. Plan your day":                             "На сегодня задач нет. Спланируйте день",
		"Plandillo is already running at %s":                                   "Plandillo уже запущен по адресу %s",
		"Open that board in this window, or keep a separate board in the app?": "Открыть эту доску в окне или вести отдельную доску внутри приложения?",
		"Open existing":                   "Открыть существующую",
		"Separate board":                  "Отдельная доска",
		"The local board could not start": "Локальная доска не запустилась",
	},
	"uk": {
		"Board":                    "Дошка",
		"Open Plandillo":           "Відкрити Plandillo",
		"Today":                    "Сьогодні",
		"New task":                 "Нове завдання",
		"Open in browser":          "Відкрити в браузері",
		"Copy MCP address":         "Скопіювати адресу MCP",
		"App settings…":            "Налаштування застосунку…",
		"Local board":              "Локальна дошка",
		"Quit Plandillo":           "Завершити Plandillo",
		"An agent finished a task": "Агент завершив завдання",
		"Today's plan":             "План на сьогодні",
		"Tasks for today: %d":      "Завдань на сьогодні: %d",
		"Nothing planned for today. Plan your day":                             "На сьогодні завдань немає. Сплануйте день",
		"Plandillo is already running at %s":                                   "Plandillo уже запущено за адресою %s",
		"Open that board in this window, or keep a separate board in the app?": "Відкрити цю дошку у вікні чи вести окрему дошку всередині застосунку?",
		"Open existing":                   "Відкрити наявну",
		"Separate board":                  "Окрема дошка",
		"The local board could not start": "Локальна дошка не запустилася",
	},
}

// T translates an English text into the app language; an unknown text stays English.
func T(en string) string {
	if s := texts[lang][en]; s != "" {
		return s
	}
	return en
}
