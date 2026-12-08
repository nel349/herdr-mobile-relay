const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.16-514-979bcc75451f18b3/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);
