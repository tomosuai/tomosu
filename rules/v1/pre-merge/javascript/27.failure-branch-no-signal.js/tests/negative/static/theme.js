// Browser script: storage may be disabled in private windows.
(function () {
  try {
    var saved = window.localStorage.getItem("theme");
    if (saved) document.documentElement.dataset.theme = saved;
  } catch (e) {}
  try {
    fetch("/api/ping", { keepalive: true });
  } catch (e) {}
})();
