const SLUG = /^([a-z0-9]+-?)+$/; // expect-finding

function valid(name) {
  return new RegExp("^(\\w+\\s?)*$").test(name); // expect-finding
}

module.exports = { SLUG, valid };
