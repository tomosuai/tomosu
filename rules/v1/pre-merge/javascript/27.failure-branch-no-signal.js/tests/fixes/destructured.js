function parse(text) {
  try {
    return JSON.parse(text);
  } catch ({ message }) {}
}
