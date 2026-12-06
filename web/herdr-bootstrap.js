const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.12-509-75c5e406cc8db795/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);
