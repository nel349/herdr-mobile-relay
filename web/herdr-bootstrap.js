const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.10-507-bc7d185b04aa45a3/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);
