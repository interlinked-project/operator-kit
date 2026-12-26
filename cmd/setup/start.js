// Asks this computer for the two links of a new call.
const at = (id) => document.getElementById(id);
at("ask").addEventListener("submit", async (event) => {
  event.preventDefault();
  at("links").hidden = true;
  at("words").textContent = "Making the links\u2026";
  const answer = await fetch("make", { method: "POST",
    body: JSON.stringify({ minutes: Number(at("minutes").value) }) })
    .catch(() => null);
  if (!answer || !answer.ok) {
    at("words").textContent = answer && answer.status === 403
      ? "Open the clan's link to calls again."
      : "The call could not be made. Try again in a minute.";
    return;
  }
  const call = await answer.json();
  at("guest").value = call.guest;
  at("host").href = call.host;
  at("words").textContent = "";
  at("links").hidden = false;
});
at("copy").addEventListener("click", async () => {
  await navigator.clipboard.writeText(at("guest").value);
  at("copy").textContent = "Copied";
});
