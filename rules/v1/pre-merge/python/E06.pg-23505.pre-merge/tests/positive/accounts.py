import psycopg
from sqlalchemy.exc import IntegrityError


def register(conn, email, name):
    try:
        conn.execute("INSERT INTO accounts (email, name) VALUES (%s, %s)", (email, name))
        conn.commit()
    except psycopg.errors.UniqueViolation:  # expect-finding
        pass
    return {"email": email}


def add_member(session, member):
    try:
        session.add(member)
        session.commit()
    except IntegrityError:  # expect-finding
        return True
    return True


def claim_username(conn, user_id, username):
    try:
        conn.execute("UPDATE users SET username = %s WHERE id = %s", (username, user_id))
        conn.commit()
    except psycopg.errors.UniqueViolation:  # expect-finding
        conn.rollback()
        return {"username": username}
    return {"username": username}
