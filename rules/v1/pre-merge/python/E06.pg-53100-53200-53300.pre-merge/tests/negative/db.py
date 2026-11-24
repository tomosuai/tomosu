from sqlalchemy import create_engine

engine = create_engine("postgresql+psycopg://app@db/shop", pool_size=10, max_overflow=5, pool_timeout=5)
