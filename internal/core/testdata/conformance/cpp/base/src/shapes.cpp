#include "shapes.h"

double Circle::area() const { return 3.14; }
double Square::area() const { return 1.0; }

double total(const Shape& a, const Shape& b) { return a.area() + b.area(); }
int helper() { return 1; }
