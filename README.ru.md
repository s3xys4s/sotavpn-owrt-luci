# Sota Gateway

[![Сборка OpenWrt и регрессионные тесты](https://github.com/s3xys4s/sotavpn-owrt-luci/actions/workflows/openwrt-release.yml/badge.svg?branch=master)](https://github.com/s3xys4s/sotavpn-owrt-luci/actions/workflows/openwrt-release.yml)
[![Последний релиз](https://img.shields.io/github/v/release/s3xys4s/sotavpn-owrt-luci)](https://github.com/s3xys4s/sotavpn-owrt-luci/releases/latest)
[![OpenWrt ARM64](https://img.shields.io/badge/OpenWrt-ARM64-00B5E2?logo=openwrt&logoColor=white)](#сборка-пакетов-openwrt)

[English](README.md) · [Инструкции для ИИ-агентов](AGENTS.md)

Sota Gateway подключает ARM64-роутер с OpenWrt к VPN Sota Connect. Устройства в локальной сети используют роутер как шлюз. В LuCI можно выбрать сервер и протокол, направить отдельные IPv4-сети и домены через VPN или WAN и сравнить внешние IP обоих соединений.

Sota Gateway — **проект, сгенерированный ИИ** с помощью OpenAI Codex. Шлюз использует оригинальное VPN-ядро `kittend` из Sota Connect.

## Установка и подключение

**1. Скачайте комплект для своего Routerich AX3000.** В LuCI откройте **Статус → Обзор** и посмотрите версию OpenWrt. В разделе **Assets** последнего релиза выберите ZIP для своей прошивки. [Скачать готовые пакеты](https://github.com/s3xys4s/sotavpn-owrt-luci/releases/latest)

| Версия OpenWrt | Окончание имени ZIP | Менеджер пакетов |
| --- | --- | --- |
| 24.10.8 | `OpenWrt-24.10.8.zip` | `opkg` (IPK) |
| 25.12.6 | `OpenWrt-25.12.6.zip` | `apk` (APK) |

**2. Скопируйте файлы на роутер.** На компьютере распакуйте всё содержимое одного ZIP в пустую папку `sota-install`. Откройте терминал в родительской папке и замените `192.168.1.1` на IP своего роутера. Первая команда покажет модель, прошивку и свободное место. В `/tmp` должно поместиться содержимое ZIP, а в `/overlay` потребуется около 42 МиБ для исполняемых файлов плюс место для зависимостей.

```sh
ssh root@192.168.1.1 "ubus call system board && df -h /tmp /overlay"
scp -O -r sota-install root@192.168.1.1:/tmp/
ssh root@192.168.1.1
```

**3. Установите пакеты.** В открывшейся SSH-сессии выполните блок для своей версии. Роутеру нужен доступ к репозиториям установленной прошивки, чтобы скачать зависимости, включая подходящий модуль `kmod-tun`.

**OpenWrt 24.10.8**

```sh
cd /tmp/sota-install &&
sha256sum -c SHA256SUMS &&
opkg update &&
opkg install ./sota-gateway_*_aarch64_cortex-a53.ipk ./luci-app-sota_*_all.ipk
```

**OpenWrt 25.12.6**

```sh
cd /tmp/sota-install &&
sha256sum -c SHA256SUMS &&
cp ./sota-lab.pem /etc/apk/keys/sota-lab.pem &&
apk update &&
apk verify ./sota-gateway-*.apk ./luci-app-sota-*.apk &&
apk add ./sota-gateway-*.apk ./luci-app-sota-*.apk
```

**4. Запустите службу.** После успешной установки выполните на роутере команды для обеих версий OpenWrt.

```sh
/etc/init.d/sota enable &&
/etc/init.d/sota start &&
/etc/init.d/firewall reload &&
/etc/init.d/rpcd restart
```

**5. Проверьте соединение в LuCI.** Обновите страницу и откройте **Сервисы → Sota Gateway**. В **Сеть и DNS** выберите LAN-интерфейс клиентов, обычно `br-lan`, и примените настройки. Если в настройках межсетевого экрана включена программная или аппаратная разгрузка потоков, выключите её до запуска VPN. В разделе **Подключение → Ключ подписки** сохраните ключ Sota, выберите сервер и нажмите **Старт**. Кнопка **Проверить IP** покажет адреса выхода через WAN и через туннель. [Подробная инструкция для Routerich AX3000](openwrt/ROUTERICH.md)

## Возможности

- **Подключение.** «Авто» использует транспорт из профиля провайдера. VLESS и Hysteria2 можно выбрать вручную. «Старт» запоминает подключение для следующих загрузок. «Стоп» возвращает обычную маршрутизацию и DNS и сохраняет это состояние после перезагрузки. «Перезапуск» переподключает выбранный сервер. Службой управляет `procd`.
- **Маршрутизация и DNS.** Принимаются IPv4, CIDR, точные домены и wildcard по одному на строку. Можно объединять ручные правила, загруженные TXT и списки по HTTP(S) с автообновлением. Исключения имеют приоритет и идут через WAN. Доступны обычный DNS и DNS over HTTPS с bootstrap-резолвером. Доменные правила используют IPv4 из ответов DNS шлюза. Активная политика блокирует пересылку IPv6 на выбранном LAN-интерфейсе.
- **Управление соединением.** На странице подключения отображается задержка HTTPS через активный туннель. Выберите другой сервер и нажмите **Переключить сервер**. Служба и правила продолжают работать при переподключении. Совпавшие IPv4-назначения идут через VPN, исключения и остальные адреса через WAN. Кнопка **Обновить списки по ссылкам** проверяет маршруты и исключения, включая официальный CIDR-список Telegram и отдельные списки доменов и IPv4/CIDR для ChatGPT от OpenCCK.
- **Хранение списков.** OpenWrt держит скачанные списки в RAM. После перезагрузки сразу действуют ручные правила, загруженные файлы и встроенные списки. Правила по пользовательским ссылкам начинают действовать после успешной загрузки. Перезапуск службы сохраняет кэш.
- **Управление.** В LuCI есть проверка внешнего IP, журнал и справочное поле HWID. Язык определяется настройками OpenWrt. На роутере управление доступно только через LuCI. В репозитории также есть отдельная HTTP-панель с переключателем языка для доверенного Linux-стенда.

## Сборка пакетов OpenWrt

Команды ниже собирают шлюз и приложение LuCI для **Routerich AX3000**, платформа `mediatek/filogic`, архитектура `aarch64_cortex-a53`. Выберите версию из раздела **Статус → Обзор** на роутере. Для 24.10.8 получатся IPK, для 25.12.6 — подписанные APK и открытый ключ. [SDK для 24.10.8](https://downloads.openwrt.org/releases/24.10.8/targets/mediatek/filogic/) · [SDK для 25.12.6](https://downloads.openwrt.org/releases/25.12.6/targets/mediatek/filogic/)

Нужны Linux x86-64 или WSL2, файловая система Linux с учётом регистра, Go 1.23 или новее и Python 3.9 или новее. Установите инструменты, необходимые SDK. Ниже пример для Debian/Ubuntu. Команды сборки выполняйте из корня репозитория от обычного пользователя.

```sh
sudo apt-get update
sudo apt-get install build-essential clang flex bison g++ gawk gettext git libncurses-dev libssl-dev python3 python3-setuptools rsync unzip zlib1g-dev file curl ca-certificates openssl tar zstd xz-utils perl time
go version
```

**1. Получите ядро VPN.** В этом проекте разрабатываются контроллер, интерфейсы, маршрутизация, упаковка и тесты. Оригинальный движок `kittend` поставляется бинарным файлом в Sota Connect. Сценарий сверяет хеш пакета с официальным релизом, проверяет версию, архитектуру и совместимость IPC и извлекает движок в новый каталог `build/arm64`. Ключ подписки для сборки не нужен. [Релиз Sota Connect v1.8.11](https://github.com/sotavpn/sotavpn-app/releases/tag/v1.8.11)

```sh
python3 tools/candidate.py v1.8.11 '1.8.11+1892' arm64 build/arm64
```

Если официальный ARM64 DEB уже скачан, вместо первого шага выполните команду ниже. Она проверит зафиксированный SHA-256 пакета и распакует его без обращения к сети.

```sh
python3 tools/extract.py /path/to/sotaconnect_arm64.deb build/arm64 \
  --source https://github.com/sotavpn/sotavpn-app/releases/download/v1.8.11/sotaconnect_arm64.deb \
  --sha256 44ec209c690ed718879486341529dd89e01b3783790b306c2b5cfe7681ecedbd \
  --version '1.8.11+1892' --arch arm64
```

**2. Соберите контроллер и пакеты.** Укажите в `version` значение `24.10.8` или `25.12.6`. Сценарий проверит архивы, соберёт инструмент переводов соответствующей версии LuCI и сохранит SDK для повторных сборок. Для APK он создаст или использует существующую пару ключей в каталоге SDK. Сохраните закрытый ключ для подписи следующих обновлений.

```sh
set -e
version=25.12.6
sdk=$(sh tools/prepare_filogic_sdk.sh "$version")
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -tags=luci_only -trimpath \
  -ldflags='-s -w' -o build/openwrt-controller-arm64 ./cmd/panel
sh tools/build_openwrt.sh "$sdk" "build/candidate-filogic-$version"
ls "build/candidate-filogic-$version"
```

Если у вас уже подготовлен SDK для AArch64, передайте его абсолютный путь в `tools/build_openwrt.sh`. Упаковщик проверяет SHA-256 движка и метку сборки контроллера. После сборки обеих версий команда `pwsh -File tools/bundle-routerich.ps1` создаст два ZIP с инструкциями и контрольными суммами. Для неё нужен PowerShell 7.2+.

## Релизы на GitHub

Поставьте Git-тег на коммит, который хотите выпустить, в любой ветке. Команды ниже помечают текущий коммит.

```sh
git tag v0.1.0
git push origin v0.1.0
```

GitHub Actions запускает Go-тесты, собирает пакеты для обеих версий OpenWrt и прикладывает к релизу IPK, подписанные APK, открытый ключ, два установочных ZIP для Routerich и `SHA256SUMS`. Версии пакетов берутся из двух Makefile в `openwrt/`. При изменении содержимого пакета увеличьте его `PKG_RELEASE`, чтобы роутер распознал обновление.

Для собственного форка задайте Actions-секрет репозитория `SOTA_APK_SIGNING_KEY` с закрытым ключом подписи APK в формате PEM. Используйте тот же ключ для следующих обновлений. Чтобы проверить сборку перед выпуском тега, выберите **Actions → OpenWrt packages → Run workflow**. Готовые файлы можно скачать из результатов ручного запуска.

Регресс запускается при каждом push в ветку и для каждого pull request. В Chrome проверяется удаление и восстановление обоих списков ChatGPT. Два задания на ARM64 устанавливают собранные IPK/APK в чистые файловые системы Routerich. На локальных тестовых данных они проверяют LuCI и rpcd, обработку LAN-пакетов и CIDR-исключений, точные домены и wildcard, DoH с проверкой сертификата, трафик через туннель и отказ ядра. Публикация тега ждёт успешного результата обоих заданий. В pull request используется временный ключ подписи APK. Проверки с действующей подпиской и полной перезагрузкой ВМ описаны в [отчёте стенда](openwrt/REGRESSION.md).

Браузерный тест открывает собранную веб-панель в Chrome на мобильной ширине с тестовыми ответами RPC. Он проверяет оба языка, «Старт», «Стоп» и «Перезапуск», выбор протокола, диагностику IP, фильтр журнала, DoH, исключения и загрузку TXT-файла в несколько частей.

## Разработка и тесты

```sh
go test ./cmd/... ./internal/...
go test -tags=luci_only ./cmd/... ./internal/...
# Дополнительные бинарники для Linux-стенда, для архитектуры машины сборки
mkdir -p build
go build -o build/panel ./cmd/panel
go build -o build/gateway ./cmd/gateway
```

| Каталог | Содержимое |
| --- | --- |
| `cmd/panel/`, `cmd/panel/web/`, `cmd/panel/presets/` | Контроллер, отдельная веб-панель, общий редактор правил, переводы и встроенные списки |
| `cmd/gateway/`, `internal/`, `deploy/linux/` | Linux-шлюз, IPC, обработка профиля и службы systemd |
| `openwrt/` | Рецепты пакетов, страницы LuCI, настройки UCI, доступ rpcd, служба procd и правила nftables |
| `tools/`, `research/` | Сборка, регресс, описание совместимости ядра и результаты лабораторных проверок |

Сквозной регресс проходил на виртуальном OpenWrt ARM64 с отдельным LAN-клиентом. Готовые пакеты также установлены в файловые системы официальных образов Routerich обеих версий. Испытание на физическом Routerich ещё предстоит. [Отчёт о регрессе](openwrt/REGRESSION.md) · [Инструкция для Routerich](openwrt/ROUTERICH.md) · [Linux-стенд](docs/linux-lab.ru.md)
