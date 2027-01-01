# StorreServer

StorreServer передаёт видео из BitTorrent по HTTP и сохраняет выбранные фильмы, серии или целые раздачи для просмотра с диска. Веб-интерфейс входит в сервер. Проект основан на TorrServer MatriX.153 и сохраняет его API для плееров и клиентских приложений.

[Релизы](https://github.com/Litvinovis/Storreserver/releases) · [Задачи и ошибки](https://github.com/Litvinovis/Storreserver/issues) · [GitHub Actions](.github/workflows/storreserver-release.yml)

## Установка и обновление

GitHub Releases содержит сборки для **Linux, Windows, macOS, FreeBSD и Android**. Также публикуются AppImage, варианты с GStreamer и XCFramework для встраивания сервера в приложение iOS. Контрольные суммы всех файлов перечислены в `SHA256SUMS.txt`. Установщик systemd и Docker-рецепт используют Linux amd64 или arm64.

### Linux с systemd

Нужны Bash, systemd, curl, flock и стандартные Linux-утилиты. Скачайте и запустите скрипт:

```sh
curl -fsSL https://raw.githubusercontent.com/Litvinovis/Storreserver/main/installStorreserverLinux.sh -o installStorreserverLinux.sh
sudo bash ./installStorreserverLinux.sh
```

Откройте `http://<адрес-сервера>:8090`. Скрипт ставит бинарник в `/usr/local/bin/storreserver`, включает `storreserver.service` и создаёт отдельный каталог данных `/var/lib/storreserver`. Служба работает от динамического пользователя systemd.

Для обновления скачайте актуальный скрипт и запустите ту же команду. Скрипт выбирает последний стабильный релиз, проверяет SHA-256 и версию бинарника. При обновлении сохраняет предыдущий бинарник, `config.db` и `settings.json` в закрытом каталоге `/var/backups/storreserver-*`. Если служба не запустится или `/echo` не подтвердит новую версию, скрипт восстановит предыдущую установку. Повторная установка того же бинарника в работающую службу проходит без перезапуска.

```sh
sudo bash ./installStorreserverLinux.sh --version Storreserver.6.1
systemctl status storreserver.service
journalctl -u storreserver.service -n 50
```

### Обновление существующей службы TorrServer

Для активной `torrserver.service` с бинарником `/opt/torrserver/torrserver`, данными в `/opt/torrserver` и HTTP на порту 8090 используйте:

```sh
sudo bash ./installStorreserverLinux.sh --existing-torrserver
```

Режим меняет бинарник той же службы и сохраняет каталог данных, параметры запуска и имя службы. Подходит для перехода с MatriX на Storreserver и дальнейших обновлений этой установки. Для другой схемы проверьте фактический `ExecStart` и каталог `-d`, остановите службу, сделайте резервную копию бинарника и базы и замените исполняемый файл вручную.

### Ручной откат

При необходимости восстановить предыдущую версию остановите службу и восстановите бинарник и сохранённые файлы из указанной скриптом резервной копии. Для установки с `storreserver.service`:

```sh
backup=/var/backups/storreserver-ЗАМЕНИТЕ_НА_ИМЯ_КОПИИ
sudo systemctl stop storreserver.service
sudo cp -a "$backup/binary" /usr/local/bin/storreserver
for file in config.db settings.json; do
  if sudo test -f "$backup/$file"; then
    sudo cp -a "$backup/$file" "/var/lib/storreserver/$file"
  fi
done
sudo systemctl start storreserver.service
curl -fsS http://127.0.0.1:8090/echo
```

Для установки через `--existing-torrserver` используйте `torrserver.service`, бинарник `/opt/torrserver/torrserver` и каталог данных `/opt/torrserver`. При восстановлении базы вернутся метаданные на момент создания копии. Самих медиафайлов в резервной копии установщика нет.

### Ручной запуск на Linux

Скачайте бинарник своей архитектуры и `SHA256SUMS.txt` [из одного релиза](https://github.com/Litvinovis/Storreserver/releases/latest), затем:

```sh
# Для ARM64 замените amd64 на arm64 в обеих командах.
sha256sum -c --ignore-missing SHA256SUMS.txt
chmod +x Storreserver-linux-amd64
mkdir -p data
./Storreserver-linux-amd64 -d "$PWD/data" -p 8090 -i 127.0.0.1
```

Такой запуск открывает веб-интерфейс на <http://127.0.0.1:8090>. Для доступа с других устройств укажите LAN-адрес сервера или уберите `-i`, чтобы слушать на всех интерфейсах. При ручном обновлении остановите запущенный процесс, замените бинарник проверенным файлом из нового релиза и запустите его с тем же каталогом `-d`.

### Docker и Docker Compose

Из корня клона соберите локальный образ из конкретного релиза. Dockerfile проверяет контрольную сумму и запускает приложение от непривилегированного пользователя.

```sh
docker build -f docker/Dockerfile.storreserver --build-arg STORRESERVER_VERSION=Storreserver.6.1 -t storreserver:6.1 .
docker run -d --name storreserver --restart unless-stopped -p 8090:8090 -v storreserver-data:/data storreserver:6.1
```

Эквивалент для Compose из корня репозитория:

```yaml
services:
  storreserver:
    build:
      context: .
      dockerfile: docker/Dockerfile.storreserver
      args:
        STORRESERVER_VERSION: Storreserver.6.1
    image: storreserver:6.1
    restart: unless-stopped
    ports:
      - "8090:8090"
    volumes:
      - storreserver-data:/data

volumes:
  storreserver-data:
```

Запуск и обновление — `docker compose up -d --build`. Для обновления поменяйте тег релиза и образа в Compose. Именованный том сохраняет настройки, раздачи и офлайн-файлы. При подстановке каталога хоста дайте UID 10001 права записи. Для доступа только с хоста замените публикацию порта на `127.0.0.1:8090:8090`.

## Просмотр и офлайн-копии

Добавьте magnet-ссылку или `.torrent` в веб-интерфейсе. **Воспроизвести** запускает поток, **Предзагрузка** заполняет буфер. Для полного сохранения выберите нужное действие:

| Что сохранить | Где нажать | Каталог |
| --- | --- | --- |
| Фильм или раздачу целиком | **Офлайн → Скачать для офлайн-просмотра** в карточке или деталях раздачи | `offline` рядом с базой или `OfflineSavePath` |
| Отдельную серию или файл | **Скачать офлайн** в строке файла в плейлисте или во вкладке **Все файлы** | Подкаталог `episodes` в выбранном каталоге хранения |

Когда копия готова, её можно открыть обычной кнопкой просмотра без подключения к пирам. Остальные серии доступны для стриминга. **Удалить с диска** появляется у готовой копии и сохраняет раздачу в списке. Удаление самой раздачи убирает и привязанные к ней офлайн-файлы.

Для целых раздач доступны пауза, возобновление, квота, резерв места и ротация. Готовую раздачу можно закрепить, чтобы сохранить при ротации. Отдельные файлы проверяют свободное место в своём каталоге и управляются независимо от квоты целых раздач. Путь задаётся в **Настройки → Дополнительные → Офлайн-режим**. При изменении можно оставить сохранённое на месте или перенести готовые копии. У каждой серии свой сохранённый путь. Если перенос прервался на одном из файлов, уже перенесённые копии доступны в новом месте, а остальные в старом. Незавершённые загрузки остаются в исходных каталогах.

В деталях раздачи можно отметить несколько серий или выбрать все в списке сезона. Там же включается загрузка следующего видео из той же раздачи при начале просмотра. Пункт **На диске** в левом меню показывает обычные карточки раздач, у которых скачана полная копия или хотя бы один файл. Сохранённые серии и действия с ними доступны в деталях раздачи. Диагностика в деталях подсказывает, когда сервер ждёт метаданные, пиров или данные от подключённых пиров, и сравнивает скорость с битрейтом, если он известен. Готовые копии переживают перезапуск. Прерванную перезапуском загрузку отдельного файла нужно запустить заново.

### Телевизоры и внешние плееры

Укажите `http://<LAN-адрес-сервера>:8090` в клиенте с поддержкой TorrServer API. В Media Station X откройте **Settings → Start Parameter → Setup** и введите адрес сервера с портом, например `192.168.1.10:8090`. В веб-интерфейсе можно скопировать ссылку на поток или плейлист для VLC и других плееров. DLNA включается в настройках сервера.

Внешние субтитры SRT, ASS, SSA и VTT доступны через `/subs/{hash}/{id}`. Параметр `track` выбирает дорожку, `format=original` возвращает оригинал. Детали форматов и структуры раздачи описаны в [документации субтитров](server/subs/README.md).

## Настройка сервера

Основные параметры можно посмотреть через `./Storreserver --help`. Для systemd переопределите `ExecStart` через `sudo systemctl edit storreserver.service`, сохранив путь `-d` к каталогу данных. Чтобы применить изменения, выполните `sudo systemctl restart storreserver.service`. Для записи в каталог вне `/var/lib/storreserver` настройте права и разрешите путь в systemd через `ReadWritePaths=`.

| Параметр | Назначение |
| --- | --- |
| `-d PATH` | Каталог базы и настроек |
| `-p PORT`, `-i IP` | HTTP-порт и адрес прослушивания |
| `-a` | Включить HTTP Basic Auth с пользователями из `accs.db` в каталоге данных |
| `-r` | Открыть базу в режиме чтения |
| `-t PATH` | Автоматически добавлять `.torrent` из каталога |
| `-l FILE`, `-w FILE` | Файлы журнала сервера и HTTP-запросов |
| `--torrentaddr IP:PORT` | Адрес BitTorrent-клиента |
| `--proxyurl URL`, `--proxymode MODE` | Прокси для трекеров, пиров или обоих через `tracker`, `peers`, `full` |
| `--webdav`, `-f PATH` | Включить WebDAV или смонтировать FUSE на поддерживаемой системе |
| `-T TOKEN` | Включить [Telegram-бота](server/tgbot/README.md) |

### Авторизация и HTTPS

Добавьте в `accs.db` JSON-объект вида `{"имя":"пароль"}`, дайте службе права чтения и запустите сервер с `-a`. Для доступа через интернет используйте HTTPS с доверенным сертификатом или обратный прокси с TLS. Обычный HTTP подходит для доверенной локальной сети.

- `--ssl` включает HTTPS на `--sslport` (по умолчанию 8091) рядом с HTTP. Сертификат и ключ можно задать через `--sslcert` и `--sslkey`.
- `--ssl --force-https` перенаправляет HTTP на HTTPS. При добавлении `--http-media` ссылки на поток остаются доступны по HTTP для телевизоров и плееров.
- `--ssl --https-only` оставляет только HTTPS. Клиентам потребуется доверенный сертификат.
- Правила доступа по IP, Referer и Origin задаются в **Настройки → WAF** или через `/waf`. При использовании прокси проверяйте правила из сети, с которой обращаются ваши клиенты.

Проверка установщика обращается к `http://127.0.0.1:8090/echo`. Для службы с HTTPS-only, перенаправлением на HTTPS, другим портом или недоступным с loopback HTTP обновляйте бинарник вручную и проверяйте фактический адрес.

### Поиск и трекеры

- В **Настройки → Torznab** включите поиск и добавьте адрес и ключ Jackett, Prowlarr или другого совместимого индексатора. Принимаются базовые адреса с суффиксом `/api` и без него.
- Раздел **Ретрекеры** управляет добавлением, заменой или удалением трекеров. `TrackersListURL` задаёт удалённый список, `DefaultTrackers` — локальный. Дополнительные announce-адреса можно записать в `trackers.txt` рядом с базой.

## API и интеграции

| Запрос | Назначение |
| --- | --- |
| `GET /echo` | Версия сервера |
| `POST /torrents` | Добавление, список и управление раздачами |
| `GET /play/{hash}/{id}` | Воспроизведение файла |
| `GET /stream?link=<hash>&index=<id>&play` | HTTP-поток файла |
| `POST /settings`, `GET /waf` | Настройки и правила доступа |
| `GET /swagger/index.html` | Swagger UI |

Для целой офлайн-копии отправьте в `POST /torrents` JSON с `action: "offline"`, `hash` и `enable: true` для скачивания или `enable: false` для удаления. Для отдельных файлов используйте `offline_file` или `offline_file_remove` с `hash` и `index`. `offline_files` с `hash` возвращает состояния файлов по их индексам.

MCP доступен на `/mcp` порта веб-интерфейса. Настройка клиентов описана в [документации MCP](server/mcp/README.md).

## Сборка и разработка

Нужны Go 1.25.7 или новее, Node.js и Yarn Classic. Из корня репозитория соберите веб-ресурсы:

```sh
NODE_OPTIONS=--openssl-legacy-provider go run gen_web.go --clean
cd server
CGO_ENABLED=0 go build -ldflags="-s -w -checklinkname=0" -tags=nosqlite -trimpath -o ../Storreserver ./cmd
```

На Linux команда создаёт бинарник для архитектуры сборочной машины. Для кросс-сборки той же командой добавьте `GOOS=darwin GOARCH=arm64` для Apple Silicon, `GOOS=darwin GOARCH=amd64` для Intel Mac или `GOOS=windows GOARCH=amd64` для Windows и укажите выходное имя `Storreserver.exe` для Windows. Запускайте собранный бинарник с `-d` и отдельным каталогом данных. Готовые бинарники для Windows и macOS доступны в релизах. Сборка из исходников позволяет выбрать дополнительные параметры.

Для разработки веб-интерфейса из каталога `web` выполните `yarn install` и `NODE_OPTIONS=--openssl-legacy-provider yarn start`. Для тестов:

```sh
cd web
yarn test --watchAll=false --runInBand
# Из корня репозитория, в отдельной оболочке:
cd server
CGO_ENABLED=0 go test -tags=nosqlite -ldflags=-checklinkname=0 ./torr/... ./web/api/...
```

### GStreamer

Для HLS-ремуксинга и транскодирования соберите отдельный бинарник, заменив `-tags=nosqlite` на `-tags='nosqlite gst'`. Установите библиотеки и плагины GStreamer для своей системы. При необходимости укажите путь в `GSTPath` через настройки GStreamer. Проверяйте доступность через `/gst/echo`. В релизах также есть варианты с префиксом `Storreserver-gst-` для Linux, macOS и Windows.

### Выпуск релиза

[Workflow Storreserver Linux](.github/workflows/storreserver-release.yml) проверяет установщик, веб-интерфейс и Go-сервер в PR к `main`. Версия отображается в интерфейсе как `v.N` или `v.N.M`. Теги `Storreserver.N` и `Storreserver.N.M` запускает [сборку всех платформ](.github/workflows/ts_release.yml). Проверка списка сборок и генерация `SHA256SUMS.txt` выполняются перед публикацией в [Releases](https://github.com/Litvinovis/Storreserver/releases).

## Лицензия и авторы

Storreserver распространяется по [GPL-3.0](LICENSE). Основа проекта — [YouROK/TorrServer](https://github.com/YouROK/TorrServer), режим полной офлайн-загрузки вырос из [PR #931](https://github.com/YouROK/TorrServer/pull/931). Авторы исходного проекта перечислены в [README TorrServer MatriX.153](https://github.com/YouROK/TorrServer/blob/MatriX.153/README.md#thanks-to-everyone-who-tested-and-helped).
