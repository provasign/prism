#pragma once

class Shape {
public:
    virtual ~Shape() {}
    virtual double area(double scale) const = 0;
};

class Circle : public Shape {
public:
    double area(double scale) const override;
};

class Square : public Shape {
public:
    double area() const override;
};

double total(const Shape& a, const Shape& b);
