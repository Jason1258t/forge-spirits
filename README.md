# Forge Spirits

Локальная среда разработки с очередью задач, изолированными исполнителями и отдельной приёмкой результатов. Worker можно запускать без сайта. Панель получает карточки через TaskService, управление через Backend и сводные данные подключённых модулей.

**[Forge Spirits 1.1.17](https://github.com/Jason1258t/forge-spirits/releases/tag/v1.1.17)** · Linux amd64 · [Быстрый старт](https://forge-spirits.talentedhost65.chatgpt.site/get-started/) · [Лендинг](https://forge-spirits.talentedhost65.chatgpt.site/)

Скачайте архив Linux amd64, [список сумм](https://github.com/Jason1258t/forge-spirits/releases/download/v1.1.17/SHA256SUMS) и [подпись](https://github.com/Jason1258t/forge-spirits/releases/download/v1.1.17/SHA256SUMS.sig). Перед запуском [проверьте комплект](https://github.com/Jason1258t/forge-spirits/releases/download/v1.1.17/VERIFY.md). Имя архива содержит слово preview для совместимости с форматом упаковки. Для версии 1.1.17 проверяйте подпись с назначением `release`. При переходе с [OCW](docs/ocw-transition.md) создайте отдельный профиль. [Что изменилось и как обновиться](docs/release/1.1.17.md).

**[Управление через VPS](deploy/linux/viewer/README.md)** · Вход оператора с компьютера или телефона без Tailscale на клиенте. Браузер получает панель, API и события с одного HTTPS-адреса. Для проверки результатов до доставки доступны [критерии TSV и JSON](worker/contractor.md#предметные-критерии-до-доставки).

[Карта архитектуры](docs/architecture-audit-1.0.md) · [История подготовки выпуска](docs/release-readiness.md) · [Новый профиль Linux](deploy/linux/bootstrap.md) · [Испытания двух проектов](docs/iteration-14.md) · [Полный выпуск](docs/release/README.md) · [Обновление панели без остановки Worker](docs/release/panel.md)

В [полном редакторе](frontend/README.md#полный-редактор-задачи) можно вести план и журнал, собирать задачи в [фичи с общей веткой](docs/iteration-21.md). Для файлов откройте **Исполнители → нужный Worker → Модули Worker → Вложения**. [Модуль](attachments/README.md) включается отдельно. [Аудит 1.0.1](docs/architecture-audit-1.0.1.md) описывает границы хранения, права и восстановление.

## Собрать и запустить

Поддерживаемая среда исполнения и официальных выпусков — Linux amd64. macOS остаётся экспериментальной сборкой из исходников, проверяемой отдельным ручным workflow, без блокировки Linux-релиза. Нужен Go 1.27.5. Для панели также нужны Node.js и npm. Из корня репозитория в Bash или Zsh выполните

```sh
root=$PWD
profile=$(mktemp -d)
scripts/build.sh "$profile/bin"
export PATH="$profile/bin:$PATH"
export FS_CONFIG="$profile/worker.yaml"
forge-spirits init
forge-spirits config validate
forge-spirits config doctor
```

Команда `forge-spirits serve` запускает локальный демон. Для повторного запуска сохраните путь к профилю. Подробный [пример с CLI](worker/README.md) включает создание задачи, скачивание пакета и остановку. После инициализации очередь ждёт подключения исполнителя. Включайте модуль `demo` только в отдельном тестовом профиле с пустой базой. Для работы с кодом подключите [Git Contractor](worker/contractor.md) и [свою модель](gateway/README.md). Если зависимые задачи должны ждать публикации, включите [обязательную доставку](worker/contractor.md#завершение-после-доставки).

Для домашнего Linux-сервера есть [профиль systemd и Xray](deploy/linux/README.md). [Шлюз](gateway/EGRESS.md) выбирает выход по адресу конкретного подключения. В разделе «Подключения» [матрица](gateway/MATRIX.md) показывает совместимость, свежесть каталога и результаты вызовов по CLI. [Отдел исследований](research/README.md) подбирает источники через [общий модуль поиска](search/README.md).

[Подключение репозитория из кабинета](deploy/linux/README.md#репозитории-из-кабинета) позволяет выбрать ветку, среду OpenCode, маршрут модели и правила приёмки. Настройки среды можно менять, пока проект свободен. По умолчанию результат поступает в локальную ветку work. Для приватного репозитория и доставки нескольких задач в один PR настройте [доступ GitHub](deploy/linux/README.md#github-и-удалённая-доставка). См. [проверки девятой итерации](docs/iteration-9.md) и [процедуру выпуска 1.1.17](docs/release/README.md).

### Проверить библиотеку в браузере

В той же оболочке запустите Backend. Это режим доверенной однопользовательской машины. Порт остаётся на loopback. Чтобы загрузить [каталог провайдера](gateway/README.md), укажите адрес и API-ключ в кабинете или используйте привязанную к адресу переменную службы.

```sh
forge-backend-shared -local-user -data-dir "$profile/data" -tasks sqlite \
  -init-project site -origin http://127.0.0.1:5187 \
  -connections "$profile/connections.db" -analytics "$profile/panel.json"
```

В другом терминале из корня выполните

```sh
cd frontend
npm ci
FORGE_PROXY=http://127.0.0.1:8080 npm run dev:api -- --port 5187 --strictPort
```

Откройте [подключения в панели](http://127.0.0.1:5187/) и выберите «Подключения». Сводка появится после первого экспорта аналитики. Для управления Worker, просмотра сессий и получения отчётов дополнительно настройте [сертификаты и профиль связи](backend/README.md). Одно подключение к базе не включает удалённое управление.

### Выполнить цепочку задач в рабочей ветке

В разделе «Подключения» сохраните [маршрут и исполнителя](frontend/README.md). Укажите этот маршрут в профиле [Contractor](worker/contractor.md). Подключите [автоматическую доставку через JetStream](dispatch/README.md) и выберите цепочку на локальной ветке. Создайте карточки с зависимостями и поставьте их в очередь. Офис самостоятельно одобряет подходящие пакеты. Для ручной проверки есть параметр `manualApproval`. Регулярную проверку очереди и очистку кеша удобно задать в [плане офиса](worker/office/periodic.md).

### Разработать одну фичу по шагам

В полном редакторе откройте «Фича и связи». Выберите общую ветку из профиля доставки, задайте число шагов и заполните все позиции. Поставьте карточки в очередь. Следующая задача дождётся статуса «Проверено и закоммичено» и получит точный результат предыдущей. Любая обычная зависимость по-прежнему требует полного завершения. [Инструкция по выкладке, испытания и ограничения](docs/iteration-21.md).

## Карта проекта

| Задача | Реализация |
| --- | --- |
| Задачи и управление | [Контракты](contracts/README.md), [Backend](backend/README.md), [панель](frontend/README.md), [PostgreSQL](taskpg/README.md) |
| Выбор и запуск модели | [Подключения и резервирование](gateway/README.md), [четыре CLI](worker/harness/README.md), [инструкция исполнителя](worker/skills/contractor/SKILL.md) |
| Рабочая копия и проверка | [Разрешённые пути и проверка патча](worker/contractor.md), [подготовка Chromium](worker/browser/README.md) |
| Приёмка, память и обслуживание | [Офис и Obsidian](worker/office/README.md), [доставка](worker/delivery/README.md), [обновление и учёт модулей](worker/lifecycle/README.md) |
| Обмен между службами | [JetStream](exchange/README.md), [архив ордеров](exchange/cmd/forge-order-archive/README.md) |
| Наблюдения и хранение | [События, бенчмарки и аналитика](analytics/README.md), [Supabase Storage](blobhttp/README.md) |
| Проверка системы | [Сценарии](integration/README.md), [покрытие и оставшиеся работы](docs/iteration-3.md) |

[Седьмая итерация](docs/iteration-7.md) описывает доступ с Mac, выбор модели, третью доставку и исследования через JetStream. [Шестая итерация](docs/iteration-6.md) описывает домашний стенд, работу шлюза и проверку на реальной модели. В [пятой итерации](docs/iteration-5.md) разобраны проверка пакета и подтверждение доставки после перезапуска.

## Контрольная сборка

Выполняйте команды из корня. Для тестов PostgreSQL нужны initdb, pg_ctl и psql в PATH. Запускайте от непривилегированного пользователя.

```sh
uv run --offline contracts/check.py
for module in contracts taskpg gateway analytics blobhttp worker backend exchange dispatch search research integration
do
  (cd "$module" && go mod verify && go vet ./... && FS_TEST_INITDB=1 go test -race -count=1 ./...) || exit 1
done
(cd frontend && npm ci && npx playwright install chromium && npm test && npm run build && npm run e2e)
integration/run.sh
integration/office-delivery.sh
integration/project.sh
FS_TEST_RESTART=1 integration/project.sh
FS_TEST_CHAIN=1 integration/project.sh
```

Для первого наполнения кеша uv опустите --offline. Для сценариев project.sh нужны NATS JetStream, OpenCode 2.1.4 и [системная изоляция](worker/harness/README.md). Для тестов брокера установите FS_TEST_NATS_SERVER по [инструкции](exchange/README.md). Сценарии, собирающие одну панель Vite, запускайте последовательно. Они создают локальные стенды и не используют платные вызовы.
