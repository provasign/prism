#pragma once

class Shape {
public:
    virtual ~Shape() {}
    virtual double area() const = 0;
};

class Circle : public Shape {
public:
    double area() const override;
};

class Square : public Shape {
public:
    double area() const override;
};

double total(const Shape& a, const Shape& b);
int helper();
