const $ = (q) => document.querySelector(q), main = $("main").dataset, code = $("#code")
let id = ""
async function post(path, body, button) {
  $("#error").textContent = ""; button.disabled = true
  try {
    const answer = await fetch(main.api + path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) })
    const out = await answer.json().catch(() => ({}))
    if (!answer.ok) throw new Error(out.error || answer.status)
    return out
  } catch (e) { $("#error").textContent = e.message } finally { button.disabled = false }
}
function next(out) {
  if (!out) return
  id = out.id; $("#start").hidden = true; $("#confirm").hidden = false
  $("#open").hidden = !out.link; if (out.link) $("#open").href = out.link
  code.value = ""; if (!out.link) code.focus()
}
$("#telegram")?.addEventListener("click", async (e) => {
  const tab = open("", "_blank"), out = await post("/start", { way: "telegram" }, e.currentTarget)
  if (tab) { if (out) { tab.opener = null; tab.location = out.link } else tab.close() }
  next(out)
})
$("#number")?.addEventListener("submit", async (e) => {
  e.preventDefault()
  const button = e.submitter || $("#number button")
  next(await post("/start", { way: button.value, phone: e.target.phone.value }, button))
})
$("#confirm").addEventListener("submit", async (e) => {
  e.preventDefault()
  const out = await post("/check", { id, code: code.value }, e.submitter || $("#confirm button"))
  if (out) { const to = new URL(main.callback, location); to.searchParams.set("token", out.token); location.replace(to) } else code.select()
})
code.addEventListener("input", () => { if (code.value.length === 6) $("#confirm").requestSubmit() })
$("#again").addEventListener("click", () => { $("#start").hidden = false; $("#confirm").hidden = true; $("#error").textContent = "" })
