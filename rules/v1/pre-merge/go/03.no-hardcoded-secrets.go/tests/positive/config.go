package svc

import (
	"database/sql"

	"github.com/aws/aws-sdk-go-v2/credentials"
)

var creds = credentials.NewStaticCredentialsProvider("AKIAQ7XW2LMN4KPR9TZB", "wJalrXUtnFEMI/K7MDENG", "") // expect-finding

func open() (*sql.DB, error) {
	return sql.Open("postgres", "postgresql://app:Tr7!kq92xWz@db.internal:5432/shop") // expect-finding
}
