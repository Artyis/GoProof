# GoProof Verify

**GoProof проверяет контракты Go с помощью Z3 и показывает входные данные, на которых они нарушаются.**

![GoProof находит деление на ноль при b = 0](docs/scan.svg)

[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · [Скачать](https://github.com/Artyis/GoProof/releases/tag/v0.2.0-beta.8) · [Руководство](docs/guide.ru.md) · [MITNC-1.0](LICENSE)

## Зачем это нужно

Тест для `Divide(5)` проходит, но вызывающий код может передать ноль. GoProof ищет контрпример среди допустимых входных данных. Начните со сканирования существующего проекта. Сохраните известные находки в baseline, чтобы CI блокировал новые нарушения.

## Быстрый старт

Запустите из доверенного Go-модуля на Linux x64. Нужны Go 1.26+, curl и tar. В portable уже есть Z3. [Установка для Windows, macOS и Linux ARM64](docs/guide.ru.md)

```sh
set -eu
version=0.2.0-beta.8
pkg=goproof-$version-linux-amd64-portable
url=https://github.com/Artyis/GoProof/releases/download/v$version
tools=$(mktemp -d)
(
  cd "$tools"
  curl -fsSLO "$url/$pkg.tar.gz"
  curl -fsSLO "$url/SHA256SUMS"
  grep -F "  $pkg.tar.gz" SHA256SUMS | sha256sum -c -
  tar -xzf "$pkg.tar.gz"
)
export PATH="$tools/$pkg:$PATH"
goproof doctor
goproof scan
```

## Воспроизведение ошибки

Сохраните пример в `divide.go` в пустом каталоге внутри Go-модуля и выполните `goproof scan .`.

```go
package demo

// proof:ensures result <= 100
func Divide(b int) int { return 100 / b }
```

GoProof найдёт `b = 0`. Обработайте ноль в коде. Если вызывающая сторона гарантирует положительный делитель, укажите `// proof:requires b > 0` перед постусловием и повторите проверку.

### Постепенное внедрение в CI

Первую команду выполните один раз в доверенной ветке. Проверьте снимок и добавьте его в Git. Вторую запускайте в CI с утверждённым файлом.

```sh
goproof scan -write-baseline goproof-baseline.json
goproof scan -baseline goproof-baseline.json -json ./... > scan.json
```

Код 1 означает новые FAILED, код 2 — ошибку сравнения или запуска. Известные нарушения, PARTIAL и UNKNOWN остаются в отчёте. [Переход на baseline v2 и ограничения](docs/guide.ru.md)

## Сравнение инструментов

| Инструмент | Когда использовать |
|---|---|
| [go vet](https://pkg.go.dev/cmd/vet) | Найти подозрительные конструкции, например неверные аргументы Printf |
| [Staticcheck](https://staticcheck.dev/) | Проверить код на типичные ошибки, проблемы производительности и стиля |
| [Gobra](https://github.com/viperproject/gobra) | Для модульной верификации Go с помощью Viper |
| **GoProof** | Проверить контракты, поддерживаемые функции без разметки и HTTP-обработчики, отследить новые ошибки в CI |

![Результаты GoProof на 500 эталонных задачах](docs/benchmark.svg)

График показывает результаты регрессионных тестов GoProof. Доказательство ограничено моделью. Сохраняйте Go-тесты. Код доступен по лицензии [MIT + NO CLAUDE](LICENSE).
