# Проверка Forge Spirits 1.0.0

Используйте Python 3.10+ и OpenSSH с ssh-keygen -Y. Скачайте архив целевой платформы, SHA256SUMS и SHA256SUMS.sig в один каталог. Укажите его абсолютный путь в KIT. Проверяйте из корня доверенной копии исходников коммита ниже. Сверьте ключ через независимый канал. Одна лишь загрузка ключа со страницы выпуска не устанавливает доверия.

```sh
set -eu
SOURCE=2f2d343a1b15e2b50bc3ae37f98ea9a054a90c84
FINGERPRINT='SHA256:5SlD10MYeCu8fuvk4GOcKM1+w15gVZcZP0IkDsY57IU'
PUBLIC=docs/release/forge-spirits-v1.pub
TARGET=linux-amd64
RELEASES=$(mktemp -d "$HOME/forge-1.0.0.XXXXXXXX")
python3 -IB scripts/release.py "${KIT:?}" --source "$SOURCE" --key "$PUBLIC" \
  --fingerprint "$FINGERPRINT" --purpose release --extract "$TARGET" --releases "$RELEASES"
SLOT="$RELEASES/forge-spirits-preview-$SOURCE-$TARGET"
```

Для Mac замените TARGET на darwin-arm64. Если скачали оба архива, для проверки пары запустите ту же команду без --extract и --releases. При любой ошибке остановите установку. Сверьте дерево 8486a8a3cc92c23e035e38f0aa45a538baafbd28 и внутренний манифест.

- Linux amd64 `325f1c796dc50143079053981cd8ff75c2cd494729ba9eadd1dc189d15baa8ff`
- macOS arm64 `0af322ba6eb39f4b72f98093802138e966d7b08fef2b420332f7a4e02a543cc3`

На Linux выполните дополнительную проверку.

```sh
python3 -IB deploy/linux/verify-preview.py "$SLOT" --source "$SOURCE" \
  --manifest-sha256 325f1c796dc50143079053981cd8ff75c2cd494729ba9eadd1dc189d15baa8ff
```

Для первого локального запуска создайте отдельный профиль.

```sh
export PATH="$SLOT/bin:$PATH"
export FS_CONFIG="$(mktemp -d "$HOME/forge-profile.XXXXXXXX")/worker.yaml"
forge-spirits init
forge-spirits config validate
forge-spirits config doctor
forge-spirits serve
```

Сохраните путь FS_CONFIG. После init очередь ждёт исполнителя. Для нового сервера с реестром проектов используйте deploy/linux/bootstrap.md вместо этого локального примера. Управление группой описано в deploy/linux/group.md. Установка поверх существующей службы этим способом не поддерживается.
