import psycopg
from sqlalchemy.exc import IntegrityError


class Conflict(Exception):
    pass


def register(conn, email, name):
    try:
        conn.execute("INSERT INTO accounts (email, name) VALUES (%s, %s)", (email, name))
        conn.commit()
    except psycopg.errors.UniqueViolation:
        conn.rollback()
        row = conn.execute("SELECT name FROM accounts WHERE email = %s", (email,)).fetchone()
        if row[0] != name:
            raise Conflict(email)
    return {"email": email}


def add_member(session, member):
    try:
        session.add(member)
        session.commit()
    except IntegrityError:
        session.rollback()
        raise Conflict(member.email)
    return True


def parse(text):
    try:
        return int(text)
    except ValueError:
        return None


def create(conn, email):
    try:
        conn.execute("INSERT INTO accounts (email) VALUES (%s)", (email,))
    except psycopg.errors.UniqueViolation:
        conn.rollback()
        return conflict_response(email)
    return {"email": email}


def conflict_response(email):
    return {"error": "exists", "email": email}
