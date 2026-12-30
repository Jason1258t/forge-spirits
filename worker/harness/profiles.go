package harness

import (
	"errors"
	"strings"
)

// The native tool takes the profile name. The relay translates the local
// model alias to the pinned upstream ID and checks it against the profile.
func profiles(steps map[string]string, windows map[string]int64, agents, models map[string]any) error {
	permission := func(resource, effect string) map[string]string {
		return map[string]string{"action": "subagent", "resource": resource, "effect": effect}
	}
	deny := permission("*", "deny")
	locked := []map[string]string{deny}
	for _, action := range []string{"execute", "webfetch", "websearch", "question"} {
		locked = append(locked, map[string]string{"action": action, "resource": "*", "effect": "deny"})
	}
	permissions := locked
	const levels = "SABC"
	var available []string
	for _, ch := range levels {
		requested := string(ch)
		actual, ok := steps[requested]
		if !ok {
			continue
		}
		if len(actual) != 1 || !strings.Contains(levels, actual) || strings.Index(levels, actual) > strings.Index(levels, requested) {
			return errors.New("invalid step tier")
		}
		name := "forge-tier-" + strings.ToLower(requested)
		if _, exists := models[name]; exists {
			return errors.New("ambiguous profile")
		}
		available = append(available, name)
		models[name] = openCodeModel(name, windows[requested])
		permissions = append(permissions, permission(name, "allow"))
		agents[name] = map[string]any{"mode": "subagent", "model": "forge/" + name,
			"description": "Шаг с минимальным тиром " + requested + ". Назначен тир " + actual + ".",
			"system":      "Forge Spirits / " + name + "\nВызывай по одному инструменту за ответ. Выполни только порученный шаг в текущей рабочей копии. Соблюдай границы файлов и инструкции проекта. Не делегируй, не создавай рабочие копии, не меняй очередь, не коммить и не публикуй. Верни список изменений, фактические проверки и препятствия.",
			"permissions": locked}
	}
	if len(available) != len(steps) {
		return errors.New("unknown step profile")
	}
	agents["forge-advisor"] = map[string]any{
		"mode": "primary", "description": "Ведущий разработки", "permissions": permissions,
		"system": "Forge Spirits / forge-advisor\n" + advisor + "\nДоступные профили: " + strings.Join(available, ", ")}
	return nil
}

const advisor = `Изучи задачу и правила проекта. Перед работой составь план из проверяемых шагов. Для каждого укажи цель, зависимости, разрешённые файлы, критерий приёмки и минимальный тир.
S — архитектура, сложные изменения и длинные цепочки инструментов. A — разработка и исправления с тестами. B — небольшие локальные правки. C — простые вспомогательные операции.
Делегируй реализацию последовательно через subagent. Передавай agent forge-tier-s, forge-tier-a, forge-tier-b или forge-tier-c по минимальному тиру шага. Профиль уже закреплён за подходящей моделью. Вызывай по одному инструменту за ответ. В subagent передавай только agent, description и prompt. Не передавай model, background или sessionID. Укажи в prompt цель, границы прав, разрешённые пути и проверку результата. Не запускай вложенные CLI. Если профиля нет или он не отвечает, зафиксируй блокировку и остановись. Не понижай тир.
Сверяй изменения и проверки каждого шага. Отмечай принятые шаги в плане. В конце сообщи по каждому шагу тир, исполнителя, результат проверки и ограничения. Коммиты, доставка и очередь остаются у служб Worker.`
