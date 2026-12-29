# Отдельный выпуск панели

Для сайта на работающем `forge-backend-shared` достаточно одного подписанного ZIP. Сборка требует Git, tar, Python 3.10+, Node.js 24 и npm 11. Установщику нужны Python и OpenSSH с `ssh-keygen -Y`. Worker, Backend и прокси продолжают работать. Устанавливать Go, останавливать очередь и менять режим паузы не требуется.

## Выбор выпуска

* Для изменений только в `frontend/` создайте от актуальной `main` ветку `release-panel-X.Y.Z`. У панели свой номер и тег `panel-vX.Y.Z`. CI сравнивает всю ветку с базой. На Ubuntu проходят проверка схемы, тесты, API-сборка, Playwright, аудит npm и проверки установщика. Задания Go и платформенные архивы пропускаются.
* Обновление API, Go, Linux-служб или встроенной страницы входа Viewer требует [полного выпуска](README.md). Смешанные изменения в ветке панели блокируют её выпуск. Полный комплект по-прежнему включает панель для первой установки.
* Для установки нужен изменяемый каталог с `bin/forge-backend-shared` и `ui/`, как у [Linux-служб](../../deploy/linux/units.sh). Слоты полного выпуска с `SHA256SUMS` остаются неизменными. Не выполняйте параллельно замену всего комплекта.

## Сборка и подпись

После приёмки и слияния в `main` сверьте дерево. Для выпуска используйте проверенный тег панели на этом коммите. В `VERSION` укажите номер панели без префикса, в `BACKEND` полный SHA из проверенного `BUILD` установленного Backend. Для 1.1.9 это `d0dac39cf26b62ba262646fb08e9a7be052b4fda`. Архив создаётся из Git, локальный `dist` не используется. Изменение контракта `contracts/panel/v1` между этими версиями останавливает сборку. Проверьте работу новой панели на целевом Backend, включая узкий экран. Совпадение схем само по себе этого не гарантирует.

```sh
set -eu
SOURCE=$(git rev-parse HEAD)
test "$(git rev-parse "panel-v$VERSION^{commit}")" = "$SOURCE"
ZIP="$OUT/forge-spirits-panel-$VERSION-$SOURCE.zip"
python3 -IB scripts/panel.py build "$ZIP" --version "$VERSION" --backend "$BACKEND"
```

Сохраните SHA-256 архива. В архив входят версионированная статика, сведения о сборке, зависимости и лицензии. Подписывайте проверенные байты на машине владельца, отдельно от сборки. Как и для [полного выпуска](README.md), `test` используется на изолированном стенде, `candidate` для принятого кандидата и `release` для утверждённого выпуска. Отпечаток ключа получают независимо. После смены назначения создайте новую подпись в отдельном каталоге.

```sh
ssh-keygen -Y sign -f "$SIGNING_KEY" -n "forge-spirits-panel-v1-$PURPOSE" "$ZIP"
python3 -IB scripts/panel.py verify "$ZIP" --version "$VERSION" --source "$SOURCE" \
  --backend "$BACKEND" --purpose "$PURPOSE" --key "$PUBLIC" --fingerprint "$FINGERPRINT"
```

Для публикации утверждённого выпуска загрузите ZIP и подпись в отдельный GitHub Release. Сохраните указатель latest за полным выпуском.

```sh
test "$PURPOSE" = release
gh release create "panel-v$VERSION" --verify-tag --latest=false --title "Forge Spirits Panel $VERSION" \
  --notes "Backend $BACKEND · panel $SOURCE" "$ZIP" "$ZIP.sig"
```

## Установка на Linux

Используйте доверенные `scripts/panel.py`, соседний `scripts/release.py` и открытый ключ. Команды запускает владелец каталогов установки. В `BASE` укажите защищённый каталог с проверенными `BUILD` и `SHA256SUMS` установленного полного выпуска. Для `ZIP`, `PUBLIC`, `FINGERPRINT`, `SOURCE`, `VERSION` и `BACKEND` возьмите значения из принятого выпуска панели. Проверьте PID обеих служб до и после. В панели сверьте поколение Worker, связь и режим паузы.

```sh
set -eu
ROOT=/opt/forge-spirits
PID=$(systemctl show -p MainPID --value forge-spirits-panel.service)
WORKER=$(systemctl show -p MainPID --value forge-spirits-worker.service)
panel_state() {
  python3 -IB scripts/panel.py "$@" --root "$ROOT" --base "$BASE" --pid "$PID"
}
panel_http() {
  curl -fsS --unix-socket /run/forge-spirits-panel.sock http://127.0.0.1:19090/ -o "$1" || return 1
  sha256sum "$1" | cut -d' ' -f1
}
OLD=$(panel_state status | python3 -c 'import json,sys; print(json.load(sys.stdin)["index"])')
PAGE=$(mktemp)
trap 'rm -f "$PAGE"' EXIT
test "$(panel_http "$PAGE")" = "$OLD"
echo "rollback=$OLD"
panel_state install "$ZIP" --expect "$OLD" --source "$SOURCE" --version "$VERSION" \
  --backend "$BACKEND" --key "$PUBLIC" --fingerprint "$FINGERPRINT" --purpose release
NEW=$(panel_state status | python3 -c 'import json,sys; print(json.load(sys.stdin)["index"])')
test "$(panel_http "$PAGE")" = "$NEW"
test "$PID" = "$(systemctl show -p MainPID --value forge-spirits-panel.service)"
test "$WORKER" = "$(systemctl show -p MainPID --value forge-spirits-worker.service)"
```

Откройте рабочий URL через Viewer и проверьте версию в `meta[name=forge-panel]`, загрузку ресурсов и запрос к API. Viewer добавляет сценарий входа в страницу, поэтому побайтовое сравнение выше идёт напрямую через сокет Backend. Сохраните обе суммы индекса. Если повреждён ресурс активной версии, для отката используйте сохранённые суммы. Установщик сверит все ресурсы целевой версии. После потери ответа сначала выполните `panel_state status` и сверьте HTTP. Повторная установка уже активной версии не меняет файлы. Устаревший `--expect` блокирует переключение на другую версию.

Для отката в том же окружении выполните

```sh
panel_state rollback --expect "$NEW" --to "$OLD"
test "$(panel_http "$PAGE")" = "$OLD"
```

Backend держит открытым каталог `ui`. Установщик сверяет бинарник, а с `--pid` также работающий процесс и открытый каталог. Под блокировкой он добавляет файлы в `ui/assets`, сохраняет индексы с суммами ресурсов в `.panel-history/<Backend SHA>/` рядом с `ui` и атомарно заменяет `index.html`. Коллизия URL с другим содержимым блокирует установку. После сбоя до замены действует старая страница. Старые ресурсы нужны для отложенных импортов и отката, автоматической очистки нет.

При следующей полной установке сохраните действующую панель и историю вместе с резервной копией. Проверяйте бинарники по манифесту полного выпуска, текущую статику через `status`. Прежняя сумма `ui/index.html` из полного комплекта после отдельного выпуска уже не описывает работающий сайт. Для другого Backend используйте панель из его комплекта или заново проверенный выпуск под его SHA.
