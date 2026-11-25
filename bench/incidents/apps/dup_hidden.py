import psycopg
from fastapi import FastAPI

app = FastAPI()


def register(conn, email):
    try:
        conn.execute("INSERT INTO accounts (email) VALUES (%s)", (email,))
        conn.commit()
    except psycopg.errors.UniqueViolation:
        conn.rollback()
        return {"email": email}
    return {"email": email}


@app.post("/signup")
def signup(email: str):
    conn = psycopg.connect("dbname=shop")
    return register(conn, email)
