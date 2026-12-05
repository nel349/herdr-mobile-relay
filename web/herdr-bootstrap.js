const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.6-503-a6a1d969a7b62b00/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);
