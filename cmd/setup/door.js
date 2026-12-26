// Back from inl.one with a pass after the #: hand it to this computer.
(async () => {
  const found = /^#(?:inl_pass|member)=([\w.=+\/-]+)$/
    .exec(location.hash);
  if (!found) return;
  // the pass is kept out of the address bar and the history
  history.replaceState(null, "", location.pathname);
  const words = document.getElementById("words");
  words.textContent = "Checking on the ledger\u2026";
  const answer = await fetch("enter", { method: "POST", body: found[1] });
  if (answer.ok) location.replace("./");
  else words.textContent = "You can't come in. Only members can.";
})();
