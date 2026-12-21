[English](guide.md) · [Русский](guide.ru.md) · [简体中文](guide.zh-CN.md) · [GoProof](../README.ru.md)

# GoProof Verify · 0.3.0

В baseline v2 учитывается контекст ветки для выражений с известным местом в коде. Создайте новый файл на доверенном коммите, проверьте разницу и замените снимок v1. Некорректный предикат контракта блокирует запись и сравнение с кодом 2.

## Windows · Homebrew · Docker

Установщик для Linux и macOS по умолчанию использует `~/.local`. Для Windows x64 нужен Visual C++ runtime. Запустите PowerShell в доверенной среде.

```powershell
irm https://raw.githubusercontent.com/Artyis/GoProof/v0.3.0/install.ps1 | iex
goproof scan .
```

```sh
brew tap artyis/goproof https://github.com/Artyis/GoProof.git
brew install artyis/goproof/goproof
```

```sh
docker build -t goproof:0.3.0 https://github.com/Artyis/GoProof.git#v0.3.0
docker run --rm -v "$PWD:/src:ro" goproof:0.3.0 scan .
```

## Регрессионные тесты

Перед запуском проверьте созданные файлы. Поддержаны локальные функции с полным набором целочисленных и булевых аргументов для отдельных арифметических паник и простых сравнений безымянного результата с константой. Переполнение само по себе не задаёт ожидаемый ответ. Существующие файлы сохраняются.

```sh
goproof scan -generate-tests .
go test -run '^TestGoProof_' .
```

## GitHub Actions · SARIF

Используйте Linux с Go 1.26+ и checkout. По умолчанию режим строгий. Чтобы блокировать только новые находки, передайте `fail-on: new` и проверенный baseline из базовой ветки. Не выдавайте недоверенному коду токены с правом записи. SARIF пропускает известные находки и VERIFIED. Указывайте новый путь.

```yaml
name: GoProof
on: [pull_request]
permissions:
  contents: read
jobs:
  scan:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          persist-credentials: false
      - uses: actions/setup-go@v5
        with:
          go-version: '1.26.x'
      - uses: Artyis/GoProof@v0.3.0
        id: proof
        with:
          packages: ./...
      - uses: actions/upload-artifact@v4
        if: always() && steps.proof.outputs.sarif != ''
        with:
          name: goproof-sarif
          path: ${{ steps.proof.outputs.sarif }}
```

## Установка

Выберите архив с суффиксом `-portable`. Сверьте SHA-256 с контрольной суммой из доверенного источника. Распакуйте архив и оставьте `libexec` рядом с бинарником. Нужен Go 1.26+. Обычная сборка Linux и сборка из исходников ищут Z3 в PATH. В portable уже есть Z3 5.5.0.

| Платформа | Сборка | Требования |
|---|---|---|
| Linux | linux-amd64 / linux-arm64 | glibc 2.27+ / 2.38+ и libstdc++ |
| macOS 13+ | darwin-arm64 / darwin-amd64 | Apple silicon / Intel |
| Windows | windows-amd64 | x64, библиотеки Visual C++ |

Локально проверена Linux x86-64. Для остальных платформ выполнена кросс-компиляция. Архивы без цифровой подписи, сборки macOS не проходили нотарификацию Apple. Запустите команды из распакованного каталога. PATH изменится для текущего сеанса.

**Linux / macOS**

```sh
export PATH="$PWD:$PATH"
goproof doctor
```

**Windows PowerShell**

```powershell
$env:Path = "$PWD;$env:Path"
goproof doctor
```

## Начните с одного пакета

В доверенном Go-модуле выполните `goproof scan ./internal/api`, подставив путь к своему пакету. По умолчанию выбран шаблон `./...`. Для ограничения параллелизма используйте `-j 2`. Сервер не запускается. Go может загрузить зависимости. При ошибках проверьте `go list ./...`.

Проверяются явные контракты, поддерживаемые функции с целыми и булевыми значениями и именованные HTTP-обработчики. Значения query ограничены 20 байтами. Нулевое поле в контрпримере может быть недостижимо после вызова конструктора. Проверьте условия вызова. VERIFIED относится только к свойствам модели. У пропущенных объявлений нет оценки. PARTIAL и UNKNOWN указывают на пробелы в проверке.

## Baseline для CI

Один раз запишите исходные находки в доверенной ветке. Проверьте отчёт на ревью и добавьте baseline в Git. Используйте ту же версию инструмента, те же шаблоны пакетов в исходном порядке, окружение сборки и каталог относительно корня модуля.

```sh
goproof scan -write-baseline goproof-baseline.json ./...
goproof scan -baseline goproof-baseline.json -json ./... > scan.json
```

| Код | Сравнение с baseline | Строгий scan |
|---|---|---|
| 0 | Нет новых FAILED | Все выбранные результаты VERIFIED |
| 1 | Есть новый FAILED | FAILED без неполных результатов |
| 2 | Ошибка файла, пустая выборка или сбой запуска | PARTIAL, UNKNOWN, пустая выборка или ошибка |

Запись создаёт новый файл и возвращает 0 даже при наличии находок. Существующий файл не перезаписывается. При сравнении JSON `goproof.scan.v1` сохраняет все оценки. Блок `baseline` содержит числа новых (new), известных (known) и отсутствующих (absent) находок. Отсутствие означает, что находка не повторилась. Функция могла быть пропущена или получить неполную оценку. Проверяйте `counts`, `checked` и `skipped`. Режим baseline не контролирует полноту доказательств.

В файле хранятся шаблоны пакетов, имена функций и хеши относительного пути, функции, области проверки, диагностики и выражения при его наличии. Сдвиг строк и другой контрпример обычно не влияют на сравнение. Переименование или изменение выражения может дать новую находку. Одинаковые диагностики могут совпасть, а scan может вернуть только одно нарушение на функцию. После исправлений создайте снимок под другим именем и проверьте разницу перед заменой. Иначе вернувшаяся ошибка может остаться известной.

Защитите baseline от непроверенных правок в pull request. Пример для Linux CI, где доступен доверенный базовый коммит, GoProof добавлен в PATH, а BASE_SHA задан системой CI

```sh
set -eu
base=$(mktemp)
trap 'rm -f "$base"' EXIT
git show "${BASE_SHA}:goproof-baseline.json" > "$base"
goproof scan -baseline "$base" -json ./... > scan.json
```

## Другие команды

- `goproof verify -report ./...` проверяет размеченные функции. Используйте `proof:requires`, `proof:ensures` и `proof:invariant`. Предусловия принимаются как допущения. Проверяйте их в местах вызова.
- `goproof coverage -min 80 ./...` задаёт порог покрытия. `goproof verify -h` показывает параметры кеша, политик, времени и решателей.
- `goproof effects` проверяет заданный порядок вызовов. `routes`, `reach` и `verify -http-cases` исполняют код проекта. Используйте изолированный доверенный стенд. `goproof mcp ./...` и `goproof lsp ./...` работают через stdio. Защищайте отчёты и проверяйте правки ИИ.
- Сборка из исходников — `go build -o goproof .`. В Linux с Z3 в PATH выполните `sh ci/check.sh`. Набор из 500 задач проверяет регрессии. Сохраняйте Go-тесты и ревью для непокрытых зависимостей и конкурентного кода.

[Лицензия](../LICENSE) основана на [шаблоне MITNC-1.0](https://github.com/the-shop/mitnc). У зависимостей собственные лицензии.
