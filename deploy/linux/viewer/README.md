# Просмотр Forge Spirits через VPS

Браузер подключается по HTTPS и WSS к одному публичному адресу VPS. Caddy завершает TLS и передаёт запросы по Tailscale с взаимной проверкой сертификатов в отдельную службу forge-viewer на домашнем Linux. Та проверяет Host, пароль и Origin, затем обращается к операторскому Unix-сокету панели. Служба не использует сокет Tailscale Serve и не меняет список доверенных устройств.

Учётная запись **operator** даёт все права локального оператора во всех проектах, включая управление очередью, исполнителями, файлами, моделями и доставкой. Отдельных ролей и второго фактора нет. VPS видит запросы и пароль. Используйте доверенный VPS и храните пароль в менеджере паролей. Не включайте запись тел запросов, Cookie и Set-Cookie.

Вход через HTML-форму выдаёт случайный идентификатор сеанса в cookie `__Host-forge-session` с Secure, HttpOnly и SameSite=Strict на 12 часов. Служба хранит до 32 сеансов в памяти. После шести ошибок с одного IP или ста ошибок суммарно до конца минутного окна возвращается 429. Первый публичный прокси Caddy должен заменять клиентский X-Forwarded-For. Для всех записей и подписки на /api/v1/events требуется точный HTTPS Origin. Ключи идемпотентности, If-Match, тело и метаданные вложений передаются в Backend. Cookie и заголовки авторизации остаются на входе.

Кнопка «Выйти» в шапке отзывает текущий сеанс и закрывает связанные WebSocket. Другие устройства могут работать дальше. Перезапуск службы завершает все сеансы. Отзыв не отменяет уже переданные команды. При потере ответа сверьте квитанцию по ID и состояние Worker перед новым действием. [Частная панель](../README.md#частный-https-для-одного-mac) доступна независимо.

## Вход с телефона или компьютера

Откройте выданный администратором адрес целиком, включая порт. В форме оставьте логин **operator** и введите только часть строки после первого двоеточия из файла operator.txt. Сохраните пароль в личном менеджере паролей. На устройстве не нужны клиент Tailscale, SSH и сертификат VPS. После входа откройте «Исполнители» и выберите Worker. На узком экране кнопка выхода отображается значком справа вверху.

| Что видно | Что проверить |
| --- | --- |
| Форма открылась, API вернул 401 | Войдите заново. Учётные данные старой версии viewer больше не действуют |
| 403 при записи или подписке | Открыт ли настроенный HTTPS-адрес с точным портом, сохранены ли Host и Origin |
| 429 | Дождитесь следующего минутного окна перед повторным входом |
| 502 или 504 | Администратору следует проверить доступность домашнего узла с VPS, службу forge-viewer, срок сертификатов и сокет панели |
| Панель открылась, события недоступны | Проверьте WSS /api/v1/events и раздельно состояние каналов управления и событий Worker |

## Подготовка

Нужны действующий [профиль systemd](../README.md) с сокетом /run/forge-spirits-panel.sock режима 0600 и локальным Host 127.0.0.1:19090, свободный порт 11443 в tailnet, Caddy с dns.providers.duckdns на VPS и запись DuckDNS на публичный IP VPS. Укажите DUCKDNS_TOKEN в защищённом окружении службы Caddy. Публичный порт должен принимать HTTPS. Не переназначайте порт другого процесса.

В [проверенном комплекте Linux](../../../docs/release/README.md) задайте SLOT равным абсолютному пути распакованного архива и перейдите в его deploy/linux/viewer. Программа уже содержит логотип, фон и шрифты. При работе из исходников оставьте SLOT пустой. В этом случае нужны Go 1.27.5 и зависимости панели (npm ci --ignore-scripts в каталоге frontend). Задайте PUBLIC_HOST с явным нестандартным портом, например panel-example.duckdns.org:28789. HOME_IP и VPS_IP — IPv4 из tailscale ip -4 на соответствующих машинах. OPERATOR — владелец сокета панели. Держите каталог out вне Git.

```sh
set -eu
umask 077
out=$(mktemp -d)
if [ -n "${SLOT:-}" ]; then
  cp "$SLOT/bin/forge-viewer" "$out/"
else
  go vet ./...
  go test -race -count=1 ./...
  GOOS=linux GOARCH=amd64 sh build.sh "$out/forge-viewer"
fi
python3 issue.py "$out/operator.txt" > "$out/operator.sha256"
sed -e "s/PUBLIC_HOST/${PUBLIC_HOST:?}/g" -e "s/HOME_IP/${HOME_IP:?}/g" \
    -e "s/VPS_IP/${VPS_IP:?}/g" -e "s/OPERATOR/${OPERATOR:?}/g" \
    forge-viewer.service > "$out/forge-viewer.service"
sed -e "s/PUBLIC_HOST/$PUBLIC_HOST/g" -e "s/HOME_IP/$HOME_IP/g" viewer.caddy > "$out/forge-viewer.caddy"
echo "$out"
```

Перенесите пару логин и пароль из operator.txt в защищённое хранилище. Отправьте на домашний сервер только operator.sha256, программу и unit, на VPS только forge-viewer.caddy. Для сертификатов скопируйте certificate.sh на оба сервера. Выполните один раз от root на каждом сервере со своим аргументом.

```sh
# Домашний сервер
mkdir -m 700 /etc/forge-viewer
(cd /etc/forge-viewer && sh /path/to/certificate.sh home)

# VPS
mkdir -m 750 /etc/caddy/forge-viewer
(cd /etc/caddy/forge-viewer && sh /path/to/certificate.sh vps)
```

Обменяйте **только** home.crt и vps.crt через проверенный SSH. Оба файла должны лежать рядом с локальным ключом на каждой машине. Сверьте SHA-256 копий. По умолчанию сертификаты действуют 365 дней. До истечения пересоздайте пары в отдельных каталогах и повторите обмен, затем перезапустите forge-viewer и перечитайте Caddy. Недоступность одного из узлов прерывает доступ через VPS.

## Переход с режима просмотра

Имя systemd-службы forge-viewer сохранено. Для обновления уже установленной службы оставьте сертификаты, адрес и Caddy без изменений. Заново создайте пароль через issue.py. Старая пара viewer и HTTP Basic больше не принимаются. Сохраните предыдущие unit и программу, установите новые файлы из раздела ниже. После daemon-reload выполните `systemctl restart forge-viewer`. Для отката восстановите предыдущие unit, программу и файл хеша прежнего режима, выполните daemon-reload и restart только этой службы.

## Включение и проверка

На домашнем сервере от root из каталога с доставленными файлами выполните

```sh
install -m 600 operator.sha256 /etc/forge-viewer/
install -D -m 755 forge-viewer /usr/local/libexec/forge-viewer
install -m 644 forge-viewer.service /etc/systemd/system/
systemd-analyze verify /etc/systemd/system/forge-viewer.service
systemctl daemon-reload
systemctl enable --now forge-viewer.service
systemctl is-active forge-viewer.service
```

На VPS при наличии импорта /etc/caddy/conf.d/*.caddy в Caddyfile выполните от root

```sh
chgrp caddy /etc/caddy/forge-viewer /etc/caddy/forge-viewer/*
chmod 640 /etc/caddy/forge-viewer/*
install -m 640 -g caddy forge-viewer.caddy /etc/caddy/conf.d/
caddy validate --config /etc/caddy/Caddyfile && systemctl reload caddy
```

После получения публичного сертификата проверьте из внешней сети без cookie

```sh
curl -i "https://$PUBLIC_HOST/"                               # 200, форма входа
curl -i "https://$PUBLIC_HOST/api/v1/workers"                 # 401
curl -i -H 'Origin: https://other.invalid' "https://$PUBLIC_HOST/"  # 403
curl -i -X POST "https://$PUBLIC_HOST/auth/logout"            # 403 без Origin
```

В браузере без Tailscale войдите и откройте «Исполнители». Проверьте снимок, статус «На связи» и кадр ready в /api/v1/events. На свободном тестовом Worker без очереди запишите исходную паузу и поколение. При разрешённой проверке приостановите выдачу и верните прежнее состояние. Дождитесь applied и нового снимка с правильным значением paused для каждой команды. HTTP 202 подтверждает только приём запроса. Выйдите в другой вкладке и проверьте закрытие подписок и ответ 401 на чтение API со старым идентификатором сеанса.

## Отзыв и отключение

Чтобы отозвать пароль у всех устройств, создайте новую пару командой issue.py с новым путём. Замените operator.sha256 через install с режимом 0600 и выполните systemctl restart forge-viewer. При этом открытые WebSocket закрываются, systemd заново читает файлы. Сверьте отказ со старым паролем и вход с новым. Используйте только случайный пароль из скрипта.

Для отключения выполните systemctl disable --now forge-viewer на домашнем сервере. На VPS вынесите только forge-viewer.caddy из каталога импорта, проверьте конфигурацию и перечитайте Caddy. Сверьте работу остальных сайтов и частной панели. Worker, Backend и маршруты Serve перезапускать не нужно.
