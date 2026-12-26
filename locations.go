package main

import "strings"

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
	un := func(name string, x, y float64, side string) Exit {
		return Exit{Name: name, Kind: "un", X: x, Y: y, HasPos: true, Side: side}
	}

	eotlBounds := MapBounds{Bounds: [2][2]float64{{400, -400}, {-400, 400}}, Rotation: 180}

	return []Location{
		place("ground-zero", "Эпицентр", "epitsentr",
			MapBounds{Bounds: [2][2]float64{{249, -124}, {-99, 364}}, Rotation: 180},
			[]string{"Гараж", "1 этаж", "2 этаж", "3+ этаж"},
			exit("Пункт МЧС", 31, 6, "Север"),
			exit("Спуск в подвал в Nakatani", 77, 94, "Юг"),
			car("А-Выход полицейский кордон", 77, 48, "Восток"),
			exit("Проспект Мира (сигнал)", 9, 18, "Запад"),
			exit("Блокпост Диких (совм.)", 69, 82, "Юг"),
		),
		place("customs", "Таможня", "tamozhnya",
			MapBounds{Bounds: [2][2]float64{{698, -307}, {-372, 237}}, Rotation: 180},
			[]string{"Подземка", "1 этаж", "2 этаж", "3 этаж", "4+ этаж"},
			exit("Перекрёсток", 97, 42, "Восток"),
			exit("Трейлерный парк", 95, 13, "Восток"),
			exit("ЗБ-1011", 7, 33, "Запад"),
			exit("Старая заправка", 36, 24, "Центр"),
			exit("ЖД к Резерву", 20, 96, "Юг"),
			car("А-Выход у общаги", 48, 94, "Юг"),
			exit("ЗБ-1013", 45, 36, "Центр"),
			exit("Проход через ЖД пути (сигнал)", 55, 58, "Центр"),
			exit("Подвал котельной (совм.)", 30, 44, "Запад"),
		),
		place("woods", "Лес", "les",
			MapBounds{Bounds: [2][2]float64{{646, -914}, {-761, 442}}, Rotation: 180},
			[]string{"Поверхность"},
			exit("Окраины", 21, 94, "Запад"),
			exit("Северный пост ООН", 86, 62, "Восток"),
			exit("Южный пост ООН", 84, 89, "Восток"),
			exit("Ворота ВС РФ", 61, 86, "Восток"),
			car("А-Выход на мосту", 80, 30, "Север"),
			exit("ЗБ-014", 15, 72, "Запад"),
			exit("ЗБ-016", 74, 68, "Восток"),
			exit("Проход у ЛЭП (сигнал)", 5, 61, "Запад"),
			exit("Мост дружбы (совм.)", 87, 77, "Восток"),
		),
		place("factory", "Завод", "zavod",
			MapBounds{Bounds: [2][2]float64{{77, -64.5}, {-65.5, 67.4}}, Rotation: 90},
			[]string{"Туннели", "1 этаж", "2 этаж", "3 этаж"},
			exit("Ворота 3", 3, 13, "Запад"),
			exit("Ворота во дворе", 49, 44, "Центр"),
			exit("Ворота 0", 9, 98, "Запад"),
			exit("Ворота у медицинской палатки", 97, 66, "Восток"),
			exit("Подвалы", 48, 69, "Центр"),
		),
		place("interchange", "Развязка", "razvyazka",
			MapBounds{Bounds: [2][2]float64{{598, -442}, {-433, 426}}, Rotation: 180},
			[]string{"Гараж / 1 эт.", "2 этаж", "3+ этаж"},
			exit("КПП МЧС", 89, 82, "Восток"),
			exit("Выход на железной дороге", 12, 3, "Запад"),
			car("А-Выход у ТЭЦ", 88, 9, "Север"),
			exit("Безопасная комната", 58, 67, "Центр"),
			exit("Тропа к реке (сигнал)", 68, 86, "Юг"),
			exit("Лагерь Диких (совм.)", 33, 52, "Запад"),
		),
		place("shoreline", "Берег", "bereg",
			MapBounds{Bounds: [2][2]float64{{504, -415}, {-1056, 618}}, Rotation: 180},
			[]string{"Подвал", "1 этаж", "2 этаж", "3+ этаж"},
			exit("Тоннель", 9, 72, "Запад"),
			exit("Переход на Маяк", 4, 15, "Запад"),
			exit("Дорога на Таможню", 88, 42, "Восток"),
			exit("ЖД-мост", 98, 69, "Восток"),
			exit("Лодка на причале", 54, 95, "Юг"),
			car("А-Выход дорога на север", 66, 4, "Север"),
			exit("Тропа альпиниста", 42, 19, "Север"),
			exit("Путь контрабандиста (совм.)", 73, 17, "Север"),
		),
		place("lighthouse", "Маяк", "mayak",
			MapBounds{Bounds: [2][2]float64{{515, -998}, {-545, 725}}, Rotation: 180},
			[]string{"Поверхность"},
			exit("Южная дорога", 76, 82, "Юг"),
			exit("Северный блокпост", 38, 1, "Север"),
			exit("Переход на Берег", 84, 51, "Восток"),
			exit("Тропа через перевал", 73, 54, "Восток"),
			exit("Бронепоезд", 47, 7, "Север"),
			car("Дорога к военной базе А-Выход", 54, 21, "Север"),
			exit("Боковой тоннель (совм.)", 42, 41, "Центр"),
		),
		place("reserve", "Резерв", "rezerv",
			MapBounds{Bounds: [2][2]float64{{289, -274}, {-303, 272}}, Rotation: 180},
			[]string{"Бункер", "Поверхность"},
			exit("Д-2", 53, 72, "Центр"),
			exit("Гермозатвор бункера", 39, 15, "Север"),
			exit("Бронепоезд", 25, 24, "Запад"),
			exit("Канализационный люк", 42, 65, "Центр"),
			exit("Спуск со скалы", 50, 88, "Юг"),
			exit("Дикие места (совм.)", 83, 47, "Восток"),
		),
		place("streets-of-tarkov", "Улицы Таркова", "ulici",
			MapBounds{Bounds: [2][2]float64{{323, -295}, {-280, 532}}, Rotation: 180},
			[]string{"Подземка", "1 этаж", "2 этаж", "3 этаж", "4 этаж", "5+ этаж"},
			exit("Упавший кран", 18, 69, "Запад"),
			exit("Место крушения", 2, 85, "Запад"),
			exit("Разрушенный дом", 94, 78, "Восток"),
			exit("КПП у выставочного центра", 18, 24, "Север"),
			exit("Двор-колодец", 79, 96, "Юг"),
			exit("Река в коллекторе", 98, 59, "Восток"),
			exit("Лифт в стилобате", 35, 76, "Центр"),
			car("А-выход Такси на Приморском", 54, 91, "Юг"),
			exit("Улица Климова (сигнал)", 97, 42, "Восток"),
			exit("Подвал в Pinewood (совм.)", 66, 44, "Центр"),
		),
		place("labs", "Лаборатория", "laboratoriya",
			MapBounds{Bounds: [2][2]float64{{-80, -477}, {-287, -193}}, Rotation: 270},
			[]string{"Тех. уровень", "1 этаж", "2 этаж"},
			exit("Парковка", 25, 28, "Запад"),
			exit("Ангар", 76, 56, "Восток"),
			exit("Центральный лифт", 49, 53, "Центр"),
			exit("Лифт медблока", 26, 77, "Запад"),
			exit("Грузовой лифт", 52, 79, "Юг"),
			exit("Вентиляционная шахта", 37, 65, "Центр"),
			exit("Накопительный коллектор", 48, 86, "Юг"),
		),
		place("terminal", "Терминал", "terminal",
			MapBounds{Bounds: [2][2]float64{{463, -580}, {-433, 475}}, Rotation: 180},
			[]string{"Поверхность"},
			exit("Катер «Зубр» (сюжет)", 85, 86, "Восток"),
		),
		{
			ID:     "end-of-the-line",
			Name:   "Конечная",
			Image:  "/maps/end-of-the-line.svg",
			URL:    "https://tarkov.help/ru/map/end-of-the-line",
			Floors: []string{"Нижний уровень", "Платформы / Депо", "Верхний вестибюль"},
			Bounds: &eotlBounds,
			Exits: []Exit{
				exit("Западный туннель", 12, 40, "Запад"),
				un("Терминал ООН", 88, 40, "Восток"),
				exit("Восточный коллектор", 76, 82, "Восток"),
				exit("Технические шахты", 27, 82, "Юг"),
			},
		},
	}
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
		case "endoftheline", "eotl", "endline", "metro", "depot", "конечная":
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
