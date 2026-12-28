# Какие архитектурные границы проверяют тесты

Проверка основана на версии 1.1.6 (`7ec36f4`) и сценариях ветки 1.1.7. Здесь перечислены наблюдаемые свойства и способы их нарушить. Процент покрытия строк не показывает, переживёт ли система потерю подтверждения.

## Где заканчивается автоматическая проверка

1. **Файлы исполнителя.** Профиль проекта разрешает конкретные пути. Текст поручения не меняет этот список. При несовпадении Worker может уже потратить вызовы модели, прежде чем [сборщик патча](../worker/internal/runner/git.go) вернёт `unsafe_changes`. До постановки сравните выходы с `paths`, ревизией профиля и текущей веткой. Если у следующих карточек другие пути, создайте их как `pending`. Переключайте профиль [штатным редактором](../worker/projectprofile/README.md) между доставками и перечитывайте активную ревизию. Заблокированная карточка в очереди также удерживает профиль.
2. **Качество результата.** [Проверка text](../worker/cmd/forge-verify/main.go) проверяет формат файла. Например, таблица с одинаковым объёмом для одной и десяти партий проходит эту проверку. Сверяйте значения с источниками, числа строк и единицы измерения независимо от `done`. Когда дальнейший запуск зависит от этой сверки, оставляйте следующую карточку вне очереди до принятия результата. Для точного сравнения TSV и JSON в 1.1.7 задайте [критерии @check/v1](../worker/contractor.md#предметные-критерии-до-доставки). Корректность исходных значений и формул проверяет владелец задачи.
3. **Заменяемость хранилищ.** История разделяется через три интерфейса. В [точке сборки](../worker/worker.go) локальный редактор карточек по-прежнему привязан к конкретному типу SQLite. Одна реализация TaskService не гарантирует, что локальная команда `task amend` доступна. Тест независимой истории не распространяет эту возможность на другие адаптеры.

## Матрица проверок

| Граница | Что должно сохраниться | Где воспроизвести |
| --- | --- | --- |
| Контракты, ядро Worker и Backend | Контракты не импортируют реализацию Forge. Worker собирается без Backend. Ядро Worker не зависит от транспорта управления. Пакет Backend не тянет реализации TaskService и локальной истории. Команда сборки общего сервера может подключать адаптеры | [TestRuntimeBoundaries](../integration/boundaries_test.go) проверяет транзитивные зависимости Go для текущей платформы |
| TaskService → Provisioner → Supervisor | После потери ответа Acquire и холодного старта сверяется исходная попытка. На паузе нет запуска. Повтор команды очереди и повторные сканирования сохраняют одно назначение | [TestAcquireReplyLostWithRepeatedWakeup](../worker/provisioner_recovery_test.go), [TestAuthorityJournalAndFences](../worker/tasksqlite/store_test.go) |
| Реестр профилей → очередь | Пока карточка в очереди, запущена или заблокирована, публикация профиля невозможна. Отказ не меняет ревизию или поколение и не блокирует другой проект | [TestProfileSwapWithBlockedSuccessor](../worker/tasksqlite/idle_test.go), [TestRegistrationRecovery](../backend/repositories/profiles_test.go) |
| TaskService, LogStorage, SessionStorage, TaskReports | Три независимые базы истории доступны после перезапуска, записи привязаны к одной попытке. Worker не открывает запасную общую базу. Потеря ответа регистрации не создаёт вторую сессию | [TestIndependentHistoryPorts](../worker/storage_ports_test.go), [TestRegistrationReplyLost](../worker/worker_test.go) |
| Зависимость и шаг фичи | Обычная зависимость ждёт завершения. Шаг фичи ждёт подтверждённого коммита, а завершение учитывает ордера. Отзыв препятствует публикации прежнего результата | [TestFeatureOneSlot и TestFeatureReplan](../worker/feature_test.go), [правила TaskService](../contracts/taskservice/v1) |
| Contractor → приёмка → доставка | Лишний файл, неверный профиль, подмена пакета и сдвиг ветки препятствуют доставке. Потерянное подтверждение не разрешает повторить запись | [TestRefusals](../worker/internal/runner/git_test.go), [проверки доставки](../worker/delivery_gate_test.go), [TestRemoteChainDispatchRestart](../dispatch/remote_test.go) |
| Офис и память | Выборка учитывает проект, отдел, роль и автора до текстового поиска. Отзыв прав меняет выдачу, экспорт не раскрывает чужую заметку | [TestScopeRevocationAndVault](../worker/office/office_test.go), [фильтр выборки](../worker/office/memory.go) |
| Брокер и архив | Перезапуск JetStream, потеря ответа и ошибка записи архива приводят к сверке или повторной выдаче события. Подтверждение связано с исходным ордером | [TestRestartAndReconcile, TestArchiveOfflineAndReplay и TestReceiptMatchesOriginalOrder](../exchange/exchange_test.go) |
| Шлюз и harness | Делегирование сохраняет лимит. Потеря ответа после действия инструмента и отказ провайдера проверяются раздельно | [TestDelegation](../worker/cmd/forge-harness/delegation_test.go), [TestLocalCLIInterruptAfterTool](../worker/cmd/forge-harness/interrupt_test.go) |
| Worker → Backend → клиент | Разрыв WSS не отменяет управление. Потерянная квитанция сверяется по ID, старое поколение отвергается. Поздний ответ не заменяет финальный отчёт предварительным | [TestLostReceiptRestart](../backend/worker_test.go), [сквозной запуск](../integration/run.sh), [клиент](../frontend/tests/transport.spec.ts) |
| Обновление | После несовместимой миграции восстанавливается рабочая версия с исходным режимом паузы | [TestRecoveryChain](../worker/lifecycle/recovery_test.go) с FS_TEST_RECOVERY=1 |

## Повторить из корня

Для короткой проверки нужны Go и заполненный кеш зависимостей модулей. Используйте [команды сборки](../README.md#контрольная-сборка) для первого запуска. Тест графа выполняет `go list -deps` без скачивания модулей и учитывает текущие GOOS, GOARCH и параметры сборки.

```sh
for module in contracts worker backend; do
  GOWORK=off go -C "$module" mod download || exit 1
done
go -C integration test -count=1 -run '^TestRuntimeBoundaries$' .
go -C worker test -race -count=1 -run '^(TestIndependentHistoryPorts|TestAcquireReplyLostWithRepeatedWakeup|TestProfileSwapWithBlockedSuccessor)$' . ./tasksqlite
```

[Сквозные сценарии](../integration/README.md) используют временные базы, Git и локальный SSE. Для запуска с JetStream задайте [FS_TEST_NATS_SERVER](../exchange/README.md). Для браузера подготовьте панель и Chromium по README. Запускайте сборки панели последовательно.

```sh
integration/run.sh
integration/office-delivery.sh
FS_TEST_DELAY_EOF=1 FS_TEST_CHAIN=1 integration/project.sh
FS_TEST_RECOVERY=1 go -C worker test -race -count=1 -run '^TestRecoveryChain$' ./lifecycle
```

Локальные сценарии не подтверждают внешнюю публикацию, установку выпуска, доступность облачной модели или изоляцию процессов на другой ОС. В тесте удалённой цепочки GitHub заменён адаптером. Отказ архива моделируется ошибкой обработчика записи.
