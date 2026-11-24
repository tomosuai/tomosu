from sqlalchemy import create_engine
from sqlalchemy.pool import NullPool


def main():
    engine = create_engine("postgresql+psycopg://app@db/shop", poolclass=NullPool)
    with engine.begin() as conn:
        conn.exec_driver_sql("VACUUM ANALYZE")


if __name__ == "__main__":
    main()
