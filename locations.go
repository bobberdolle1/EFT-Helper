package main

import (
	"slices"
	"strings"
)

// These are guide candidates for PMCs, not a prediction for the current raid.
// A name like «пост ООН» alone doesn't establish an UNTAR or solo restriction.
func locations() []Location {
	place := func(id, name, slug string, bounds MapBounds, floors []string, exits ...Exit) Location {
		b := bounds
		return Location{
			ID:     id,
			Name:   name,
			Image:  "/maps/" + id + ".webp",
			URL:    "https://tarkov.help/ru/map/" + slug,
			Exits:  exits,
			Floors: floors,
			Bounds: &b,
		}
	}
	exit := func(name string, x, y float64, side string) Exit {
		return Exit{Name: name, Kind: "normal", X: x, Y: y, HasPos: true, Side: side}
	}
	car := func(name string, x, y float64, side string) Exit {
		return Exit{Name: name, Kind: "car", X: x, Y: y, HasPos: true, Side: side}
	}
	// Centres from regular/maps, projected against the SVG bounds. Never
	// clamp out-of-frame extracts onto a plausible-looking road or building.

	return []Location{
		place("ground-zero", "Эпицентр", "epitsentr",
			MapBounds{Bounds: [2][2]float64{{249, -124}, {-99, 364}}, Rotation: 180},
			[]string{"Гараж", "1 этаж", "2 этаж", "3 этаж"},
			exit("Пункт МЧС", 27.98, 5.44, "Север"),
			exit("Спуск в подвал в Nakatani", 76.18, 94.07, "Юг"),
			car("А-Выход полицейский кордон", 77.16, 48.96, "Восток"),
			exit("Проспект Мира (сигнал)", 8.84, 17.52, "Запад"),
			exit("Блокпост Диких (совм.)", 64.3, 9.11, "Север"),
		),
		place("customs", "Таможня", "tamozhnya",
			MapBounds{Bounds: [2][2]float64{{698, -307}, {-372, 237}}, Rotation: 180},
			[]string{"Подземка", "1 этаж", "2 этаж", "3 этаж"},
			exit("Перекрёсток", 96.67, 40.55, "Восток"),
			exit("Трейлерный парк", 94.77, 13.58, "Восток"),
			exit("ЗБ-1011", 7.15, 33.18, "Запад"),
			exit("Старая заправка", 36.23, 24.43, "Центр"),
			exit("ЖД к Резерву", 19.53, 97.13, "Юг"),
			car("А-Выход у общаги", 48.31, 95.63, "Юг"),
			exit("ЗБ-1013", 46.45, 28.29, "Центр"),
			Exit{Name: "Проход через ЖД пути (сигнал)", Kind: "normal"},
			exit("Подвал котельной (совм.)", 55.24, 48.42, "Центр"),
			exit("Блокпост ВС РФ", 66.19, 30.98, "Восток"),
			exit("Лодка Контрабандистов", 69.11, 78.98, "Юг"),
			exit("Бункер Контрабандистов (ЗБ-1012)", 22.01, 35.8, "Запад"),
		),
		place("woods", "Лес", "les",
			MapBounds{Bounds: [2][2]float64{{646, -914}, {-761, 442}}, Rotation: 180},
			[]string{"Поверхность"},
			exit("Окраины", 21.11, 93.85, "Запад"),
			exit("Северный пост ООН", 85.52, 62.46, "Восток"),
			exit("Южный пост ООН", 84.02, 88.55, "Восток"),
			Exit{Name: "Ворота ВС РФ", Kind: "normal"},
			car("А-Выход на мосту", 80.41, 30.23, "Север"),
			exit("ЗБ-014", 14.13, 71.64, "Запад"),
			exit("ЗБ-016", 73.57, 68.22, "Восток"),
			exit("Проход у ЛЭП (сигнал)", 5.12, 61.12, "Запад"),
			exit("Мост дружбы (совм.)", 39.29, 5.16, "Север"),
			exit("ЖД-мост к Таркову", 97.83, 76.94, "Восток"),
		),
		place("factory", "Завод", "zavod",
			MapBounds{Bounds: [2][2]float64{{77, -64.5}, {-65.5, 67.4}}, Rotation: 90},
			[]string{"Туннели", "1 этаж", "2 этаж", "3 этаж"},
			exit("Ворота 3", 3.11, 13.03, "Запад"),
			Exit{Name: "Ворота во дворе", Kind: "normal"},
			exit("Ворота 0", 8.73, 98.72, "Запад"),
			exit("Ворота у медицинской палатки", 97.55, 66.34, "Восток"),
			exit("Подвалы", 73.15, 2.18, "Север"),
			exit("Ворота 2", 91.65, 22.53, "Восток"),
			exit("Проход Контрабандистов", 72.98, 20.33, "Север"),
		),
		place("interchange", "Развязка", "razvyazka",
			MapBounds{Bounds: [2][2]float64{{598, -442}, {-433, 426}}, Rotation: 180},
			[]string{"Гараж", "1 этаж", "2 этаж"},
			exit("КПП МЧС", 89.19, 81.65, "Восток"),
			exit("Выход на железной дороге", 11.95, 0.92, "Запад"),
			car("А-Выход у ТЭЦ", 87.38, 8.56, "Север"),
			exit("Безопасная комната", 62.63, 56, "Центр"),
			Exit{Name: "Тропа к реке (сигнал)", Kind: "normal"},
			exit("Лагерь Диких (совм.)", 67.46, 42.5, "Восток"),
			exit("Дыра в заборе", 79.33, 46.66, "Восток"),
		),
		place("shoreline", "Берег", "bereg",
			MapBounds{Bounds: [2][2]float64{{504, -415}, {-1056, 618}}, Rotation: 180},
			[]string{"Подвал", "1 этаж", "2 этаж", "3+ этаж"},
			exit("Тоннель", 8.18, 71.08, "Запад"),
			exit("Переход на Маяк", 3.53, 15.53, "Запад"),
			exit("Дорога на Таможню", 87.38, 40.22, "Восток"),
			exit("ЖД-мост", 98.02, 68.99, "Восток"),
			exit("Лодка на причале", 53.84, 94.79, "Юг"),
			car("А-Выход дорога на север", 67.12, 3.52, "Север"),
			exit("Тропа альпиниста", 46.04, 5.15, "Север"),
			exit("Путь контрабандиста (совм.)", 79.06, 15.48, "Север"),
			exit("Временный КПП", 87.17, 86.33, "Восток"),
			exit("Бункер в горе", 57.37, 2.83, "Север"),
		),
		place("lighthouse", "Маяк", "mayak",
			MapBounds{Bounds: [2][2]float64{{515, -998}, {-545, 725}}, Rotation: 180},
			[]string{"Поверхность"},
			exit("Южная дорога", 76.49, 82.33, "Юг"),
			exit("Северный блокпост", 37.77, 0.5, "Север"),
			exit("Переход на Берег", 82.96, 50.88, "Восток"),
			exit("Тропа через перевал", 66.37, 54.18, "Восток"),
			exit("Бронепоезд", 47.99, 7.46, "Север"),
			Exit{Name: "Дорога к военной базе А-Выход", Kind: "car"},
			exit("Боковой тоннель (совм.)", 55.03, 76.38, "Юг"),
			exit("Проход у озера", 84.18, 20.59, "Восток"),
		),
		place("reserve", "Резерв", "rezerv",
			MapBounds{Bounds: [2][2]float64{{289, -274}, {-303, 272}}, Rotation: 180},
			[]string{"Бункер", "Поверхность"},
			exit("Д-2", 69.34, 81.73, "Юг"),
			exit("Гермозатвор бункера", 38.36, 15.29, "Север"),
			exit("Бронепоезд", 25.03, 23.4, "Запад"),
			exit("Канализационный люк", 42.03, 64.18, "Центр"),
			exit("Спуск со скалы", 50.38, 88.36, "Юг"),
			exit("Дикие места (совм.)", 70.42, 24.07, "Восток"),
			exit("Выход в сторону Леса", 42.65, 9.6, "Север"),
		),
		place("streets-of-tarkov", "Улицы Таркова", "ulici",
			MapBounds{Bounds: [2][2]float64{{323, -295}, {-280, 532}}, Rotation: 180},
			[]string{"Подземка", "1 этаж", "2 этаж", "3 этаж", "4 этаж", "5+ этаж"},
			exit("Упавший кран", 17.72, 68.65, "Запад"),
			exit("Место крушения", 1.7, 84.76, "Запад"),
			exit("Разрушенный дом", 94.26, 77.37, "Восток"),
			exit("КПП у выставочного центра", 18.22, 22.98, "Север"),
			exit("Двор-колодец", 78.53, 96.15, "Юг"),
			exit("Река в коллекторе", 97.85, 62.21, "Восток"),
			exit("Лифт в стилобате", 60.99, 26.95, "Центр"),
			car("А-выход Такси на Приморском", 53.93, 91.44, "Юг"),
			exit("Улица Климова (сигнал)", 97.25, 40.89, "Восток"),
			exit("Подвал в Pinewood (совм.)", 72.52, 43.52, "Восток"),
			exit("Подвал Контрабандистов", 40.96, 41.72, "Центр"),
			exit("Блокпост Диких", 18.52, 45.62, "Запад"),
		),
		place("labs", "Лаборатория", "laboratoriya",
			MapBounds{Bounds: [2][2]float64{{-80, -477}, {-287, -193}}, Rotation: 270},
			[]string{"Тех. уровень", "1 этаж", "2 этаж"},
			exit("Парковка", 6.77, 26.83, "Запад"),
			exit("Ангар", 90.89, 56.29, "Восток"),
			exit("Центральный лифт", 50.1, 2.08, "Север"),
			exit("Лифт медблока", 46.82, 84.4, "Юг"),
			exit("Грузовой лифт", 24.1, 84.64, "Юг"),
			exit("Вентиляционная шахта", 28.23, 68.57, "Центр"),
			exit("Накопительный коллектор", 77, 79.28, "Юг"),
		),
		place("terminal", "Терминал", "terminal",
			MapBounds{Bounds: [2][2]float64{{463, -580}, {-433, 475}}, Rotation: 180},
			[]string{"Поверхность"},
			Exit{Name: "Катер «Зубр» (сюжет)", Kind: "normal"},
		),
		// No published floor plan or verified transform for this location yet.
		{ID: "end-of-the-line", Name: "Конец пути", Exits: []Exit{}},
	}
}

// Only rename a known extract when the active map feed confirms its replacement.
// The old marker remains the same physical exit, not a second way out.
func seasonalExits(loc Location, snapshot *catalogSnapshot, live []catalogMapExtract) []Exit {
	exits := slices.Clone(loc.Exits)
	if !strings.Contains(strings.ToLower(snapshot.Season.label()), "untar") {
		return exits
	}
	var old, name string
	switch loc.ID {
	case "customs":
		old, name = "Перекрёсток", "Блокпост ООН"
	case "interchange":
		old, name = "КПП МЧС", "Блокпост ООН"
	case "shoreline":
		old, name = "Дорога на Таможню", "Блокпост ООН"
	case "lighthouse":
		old, name = "Северный блокпост", "Северный блокпост ООН"
	case "streets-of-tarkov":
		old, name = "КПП у выставочного центра", "КПП ООН у выставочного центра"
	default:
		return exits
	}
	if !slices.ContainsFunc(live, func(e catalogMapExtract) bool { return e.Name == name }) {
		return exits
	}
	for i := range exits {
		e := &exits[i]
		if e.Name == old {
			e.Name, e.Note = name, "Прежнее название: "+old
		}
		// Confirmed for these two checkpoints and their respective V-Ex.
		// Other maps also have UN names, which alone do not prove a restriction.
		if loc.ID == "customs" || loc.ID == "interchange" {
			if e.Name == name {
				e.Kind = "un"
			} else if e.Kind == "car" {
				e.RequiresUN = true
			}
		}
	}
	return exits
}

// normalizeCatalogMap maps tarkov.dev normalizedName, nameId, scenePath, or RU/EN names
// to EFT Helper's canonical 12-map slug (including End of the Line).
func normalizeCatalogMap(candidates ...string) string {
	for _, raw := range candidates {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if slug, ok := locationIDs[s]; ok {
			return slug
		}
		// Extract basename from scenePath like "maps/shopping_mall.bundle" or "maps/factory_day_preset.bundle".
		low := strings.ToLower(s)
		if strings.HasPrefix(low, "maps/") {
			low = strings.TrimPrefix(low, "maps/")
			low = strings.TrimSuffix(low, ".bundle")
			low = strings.TrimSuffix(low, "_preset")
		}
		compact := norm(low)
		switch compact {
		case "groundzero", "groundzero21", "groundzerotutorial", "sandbox", "sandboxhigh", "sandboxstart", "gz", "эпицентр":
			return "ground-zero"
		case "customs", "bigmap", "таможня":
			return "customs"
		case "woods", "лес":
			return "woods"
		case "factory", "factory4day", "factory4night", "factoryday", "factorynight", "nightfactory", "завод":
			return "factory"
		case "interchange", "shoppingmall", "развязка":
			return "interchange"
		case "shoreline", "берег":
			return "shoreline"
		case "lighthouse", "маяк":
			return "lighthouse"
		case "reserve", "rezervbase", "резерв":
			return "reserve"
		case "streetsoftarkov", "tarkovstreets", "streets", "city", "улицы", "улицытаркова":
			return "streets-of-tarkov"
		case "labs", "thelab", "thelabdark", "laboratory", "laboratorydark", "лаба", "лаборатория":
			return "labs"
		case "terminal", "терминал":
			return "terminal"
		case "endoftheline", "endofline", "eotl", "endline", "metro", "depot", "конечная", "конецпути":
			return "end-of-the-line"
		}
		switch {
		case strings.Contains(compact, "endoftheline") || strings.Contains(compact, "endline") || strings.Contains(low, "конечн"):
			return "end-of-the-line"
		case strings.Contains(compact, "sandbox") || strings.Contains(compact, "groundzero"):
			return "ground-zero"
		case strings.Contains(compact, "bigmap") || strings.Contains(compact, "customs"):
			return "customs"
		case strings.Contains(compact, "tarkovstreets") || strings.Contains(compact, "streetsoftarkov"):
			return "streets-of-tarkov"
		case strings.Contains(compact, "rezerv") || strings.Contains(compact, "reserve"):
			return "reserve"
		case strings.Contains(compact, "factory"):
			return "factory"
		case strings.Contains(compact, "shoppingmall") || strings.Contains(compact, "interchange"):
			return "interchange"
		case strings.Contains(compact, "laboratory"):
			return "labs"
		}
	}
	return ""
}
