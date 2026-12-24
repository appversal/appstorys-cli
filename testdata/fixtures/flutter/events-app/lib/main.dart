import 'package:flutter/material.dart';
import 'package:appstorys_sdk_3_0/appstorys.dart';

void main() {
  AppStorys.initialize(const String.fromEnvironment('APPSTORYS_API_TOKEN'));
  runApp(const MaterialApp());
}
