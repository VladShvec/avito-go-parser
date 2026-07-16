# avito-go-parser

В проекте остался один entrypoint: `cmd/parser`. У него два раздельных
режима:

- по умолчанию парсятся поисковые фильтры категории из `-url`;
- с `-create-form` загружаются cookies, открывается `/additem`, проходится
  wizard категорий и парсятся поля формы создания.

Cookies не применяются к обычному парсингу фильтров.

## Фильтры категории

Parser не зависит от конкретной категории: он открывает URL и читает
фильтры из DOM. Этот режим не использует cookies, `-path` или wizard
создания объявления.

```bash
go run ./cmd/parser \
  -url https://www.avito.ru/moskva/velosipedy \
  -o filters.json
```

## Поля формы объявления

Режим включается только флагом `-create-form`. Передавать `-url` не нужно:
parser сам откроет `https://www.avito.ru/additem`.

```bash
go run ./cmd/parser \
  -create-form \
  -path "Работа>Вакансии" \
  -cookies cookies.json \
  -o create_vacancy.json
```

Порядок работы:

1. Parser читает cookies из `-cookies` до открытия Avito.
2. Cookies устанавливаются в Chrome для авторизованной сессии.
3. Parser открывает `/additem` и ждёт category wizard.
4. Последовательно выбираются шаги из `-path`, разделённые `>`.
5. Из загруженной формы извлекаются её поля и варианты: `select`, checkbox,
   radio, multiselect, text, textarea, file и другие контролы.

Cookies можно передать как JSON-export браузера или как файл со сырым
значением Cookie header. Если `-cookies` не передан, используется `cookies.txt`.
Файлы cookies содержат данные сессии и не должны попадать в Git.

В JSON этого режима возвращается `fields`, а не `filters`.

## Переход со старых команд

| Раньше | Сейчас |
|---|---|
| `go run . -url <url>` | `go run ./cmd/parser -url <url>` |
| `go run ./cmd/vacancies -url <url>` | `go run ./cmd/parser -url <url>` |
| `go run ./cmd/electronics -url <url>` | `go run ./cmd/parser -url <url>` |
| `go run ./cmd/laptops -url <url>` | `go run ./cmd/parser -url <url>` |
| `go run ./cmd/createform ...` | `go run ./cmd/parser -create-form ...` |

## Опции

```text
-url          Avito URL (обязателен только для фильтров)
-create-form  парсить форму /additem вместо фильтров
-o         JSON-файл, по умолчанию filters.json
-headless  запуск Chrome без UI
-wait      ожидание отрисовки (только для фильтров)
-timeout   общий timeout parser
-path      обязательный wizard path для `-create-form`, разделитель `>`
-cookies   файл cookies для `-create-form` (по умолчанию cookies.txt)
```

## Требования

- Go 1.26+
- Google Chrome или Chromium
