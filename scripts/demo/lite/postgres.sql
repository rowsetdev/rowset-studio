CREATE SCHEMA sales;
CREATE TABLE sales.customers (id INTEGER PRIMARY KEY, name TEXT NOT NULL, city TEXT);
CREATE TABLE sales.orders (id INTEGER PRIMARY KEY, customer_id INTEGER REFERENCES sales.customers(id), total NUMERIC(12,2), status TEXT);
INSERT INTO sales.customers VALUES (1,'Ayşe','İstanbul'),(2,'Can','Ankara'),(3,'Deniz','İzmir');
INSERT INTO sales.orders VALUES (101,1,125.50,'paid'),(102,2,89.90,'pending'),(103,1,240.00,'paid'),(104,3,45.00,'cancelled');
