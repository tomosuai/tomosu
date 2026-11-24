from sqlalchemy.exc import IntegrityError


def slugify(text):
    return text.lower().replace(" ", "-")


def create(session, book):
    # Each attempt uses a new slug: not the same data again.
    for i in range(10):
        try:
            session.add(book)
            session.commit()
            return book
        except IntegrityError:
            session.rollback()
            book.slug = slugify(f"{book.name} {i + 1}")
    raise RuntimeError("no free slug")


def create_with_suffix(session, book):
    for i in range(10):
        try:
            session.add(book)
            session.commit()
            return book
        except IntegrityError:
            book.suffix = i + 1
    raise RuntimeError("no free name")
