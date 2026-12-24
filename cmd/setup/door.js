// Back from inl.one with a proof after the #: hand it to this computer.
(async () => {
  const found = /^#member=(.+)$/.exec(location.hash);
  if (!found) return;
  // the proof is kept out of the address bar and the history
  history.replaceState(null, "", location.pathname);
  const text = atob(found[1].replace(/-/g, "+").replace(/_/g, "/"));
  const body = new TextDecoder().decode(
    Uint8Array.from(text, (c) => c.charCodeAt(0)));
  const words = document.getElementById("words");
  words.textContent = "Checking on the ledger\u2026";
  const answer = await fetch("enter", { method: "POST", body });
  if (answer.ok) location.replace("./");
  else words.textContent = "You can't come in. Only members can.";
})();
