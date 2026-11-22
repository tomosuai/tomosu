from alembic import op


def upgrade():
    # A one-shot data migration: the scan runs once, not on every request.
    op.execute("UPDATE assets SET url = replace(url, 'http://cdn.old', '') WHERE url LIKE '%cdn.old%'")


def downgrade():
    pass
