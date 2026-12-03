const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.5-494-eab3c798f91aecbe/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);
