const e = new URL(window.__HERDR_ENTRY__ || "/builds/0.25.8-rc.18-516-6eda43ee032e0924/index.html", location);
  e.search = location.search;
  e.hash = location.hash;
  location.replace(e);
