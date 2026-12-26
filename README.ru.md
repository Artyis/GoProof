# GoProof

**Находите ошибки в Go, которые пропускают тесты.**<br>
Запустите `goproof scan ./...` без аннотаций. GoProof покажет, на каких входных данных возникает паника или переполняется целое число.<br>
Добавьте контракты для важных функций, и GoProof с помощью Z3 проверит их выполнение для всех допустимых входных данных.

[![CI](https://github.com/Artyis/GoProof/actions/workflows/goproof.yml/badge.svg?branch=main)](https://github.com/Artyis/GoProof/actions/workflows/goproof.yml) [![Release](https://img.shields.io/github/v/release/Artyis/GoProof)](https://github.com/Artyis/GoProof/releases/latest) ![Go 1.26+](https://img.shields.io/badge/Go-1.26%2B-007d9c)

![GoProof · InRange · int64 overflow](docs/scan.svg)

[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · [Скачать](https://github.com/Artyis/GoProof/releases/tag/v0.3.0) · [Руководство](docs/guide.ru.md) · [MITNC-1.0](LICENSE)

[Шесть библиотек Go · 27 контрактов · все 30 функций Gonum stat/combin](benchmark/real/README.ru.md)

## Зачем это нужно

Может ли проверка разрешить чтение огромного блока из пустого файла? Да, если при сложении смещения и размера происходит переполнение. GoProof ищет такие входные данные через Z3 даже без аннотаций. Проверка выполняется локально и не добавляет код в приложение.

## Быстрый старт

Linux и macOS с Go 1.26+, curl и tar. Установщик сверит контрольную сумму архива со встроенным Z3. Запускайте в доверенном Go-модуле.

```sh
curl -fsSL https://raw.githubusercontent.com/Artyis/GoProof/b4197cf0296ec212ab1450f9cbd1a64d646728a8/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
goproof scan .
```

Начните с одного пакета. Для всего модуля используйте `goproof scan ./...`. Код 1 означает найденное нарушение, 2 — неполную проверку или ошибку.

В сборке из исходников `goproof scan -extended .` добавляет методы и функции со срезами. Для этого режима нужен отдельный baseline.

[Windows · Homebrew · Docker · GitHub Actions · SARIF](docs/guide.ru.md)

## Воспроизведение ошибки

```go
package demo

func InRange(offset, size, total int64) bool {
    return offset >= 0 && size >= 0 && offset + size <= total
}
```

При `offset=1`, `size=9223372036854775807` и `total=0` сумма становится отрицательной. Оставьте обе проверки на неотрицательность и замените последнее сравнение на

```go
offset <= total && size <= total - offset
```

Повторите `goproof scan .`. Статус `VERIFIED [safety]` относится только к проверенным свойствам безопасности. Для бизнес-правил добавьте `// proof:ensures`.

```sh
goproof scan -generate-tests .  # для поддерживаемых контрпримеров
goproof scan -sarif scan.sarif .
```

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

**0.3.1-dev** · 500 задач с известными ответами. Доказано 250 верных контрактов, подтверждено 250 нарушений, 0 UNKNOWN. За 12 500 запусков Go ошибочных вердиктов на этом наборе не обнаружено.

![Результаты GoProof на 500 эталонных задачах](docs/benchmark.svg)

График показывает результаты регрессионных тестов GoProof. Доказательство ограничено моделью. Сохраняйте Go-тесты. Код доступен по лицензии [MIT + NO CLAUDE](LICENSE).
