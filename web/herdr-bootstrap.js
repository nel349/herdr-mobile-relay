const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.9-506-0d237e91a576b468/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);
