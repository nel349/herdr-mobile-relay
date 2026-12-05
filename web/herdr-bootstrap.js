const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.7-504-9caed1723a76c062/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);
