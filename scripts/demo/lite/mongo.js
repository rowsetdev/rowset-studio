const demo = db.getSiblingDB('rowset_demo');
demo.customers.insertMany([
  {_id: 1, name: 'Ayşe', city: 'İstanbul'},
  {_id: 2, name: 'Can', city: 'Ankara'},
  {_id: 3, name: 'Deniz', city: 'İzmir'}
]);
demo.orders.insertMany([
  {_id: 101, customer_id: 1, total: 125.50, status: 'paid'},
  {_id: 102, customer_id: 2, total: 89.90, status: 'pending'},
  {_id: 103, customer_id: 1, total: 240.00, status: 'paid'},
  {_id: 104, customer_id: 3, total: 45.00, status: 'cancelled'}
]);
